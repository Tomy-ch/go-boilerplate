package stream

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/sync/semaphore"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/stream/gen"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	"go-boilerplate/pkg/xerrors"
)

// tick の待ちを識別する名前。fakeSleeper は要求された待ち時間からこれを引きます。
const (
	tickHeartbeat = "heartbeat"
	tickLifetime  = "lifetime"
	tickCatchUp   = "catchup"
)

// waitTimeout は、テストが合図を待つ上限です。超えたら実装が動いていないので落とします。
const waitTimeout = 3 * time.Second

var _ net.Error = timeoutError{}

// timeoutError は、Timeout() が true を返す net.Error です。
type timeoutError struct{}

// fakeSleeper は、待ち時間ごとにテストの合図を待つ Sleeper です。heartbeat / lifetime / catch-up は
// 待ち時間が違うので、テストは起こしたい tick だけを名指しで起こせます。実時間は 1 度も進みません。
type fakeSleeper struct {
	mu    sync.Mutex
	gates map[string]chan struct{}
}

func newFakeSleeper() *fakeSleeper {
	return &fakeSleeper{gates: map[string]chan struct{}{}}
}

// Sleep は、d が指す tick の合図が来るまで待ちます。
func (s *fakeSleeper) Sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-s.gate(tickNameOf(d)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// tick は、name の待ちを 1 回だけ起こします。合図の受け手が居なければ落とします。
func (s *fakeSleeper) tick(t *testing.T, name string) {
	t.Helper()

	select {
	case s.gate(name) <- struct{}{}:
	case <-time.After(waitTimeout):
		t.Fatalf("%s の待ちが起きなかった", name)
	}
}

func (s *fakeSleeper) gate(name string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.gates[name] == nil {
		s.gates[name] = make(chan struct{})
	}

	return s.gates[name]
}

// tickNameOf は、要求された待ち時間から tick の種類を引きます。catch-up は jitter が乗るので既定に落ちます。
func tickNameOf(d time.Duration) string {
	switch d {
	case heartbeatInterval:
		return tickHeartbeat
	case maxConnectionLifetime:
		return tickLifetime
	default:
		return tickCatchUp
	}
}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// testConn は、テスト用の接続を 1 本作ります。
func testConn() *connection {
	return newConnection(1, testRequest)
}

// testFetcher は、mock の Replayer を持つ fetcher を作ります。枠は 1 本だけです。
func testFetcher(t *testing.T, conn *connection, from rt.Sequence) (*fetcher, *mock_ucrealtime.MockReplayer) {
	t.Helper()

	replayer := mock_ucrealtime.NewMockReplayer(gomock.NewController(t))
	conn.backlog.advance(from)

	return &fetcher{
		conn:     conn,
		replayer: replayer,
		sem:      semaphore.NewWeighted(1),
		sleeper:  newFakeSleeper(),
		log:      logging.NewTestLogger(t),
		metrics:  otelmetrics.NewNoopRealtimeMetrics(t),
		fetched:  from,
	}, replayer
}

// testEvent は、seq の位置の最小限の封筒です。payload を持つ形は sseTestEvent が返します。
func testEvent(seq rt.Sequence) rt.DeliveryEvent {
	return rt.DeliveryEvent{
		EventID: "evt-" + seq.String(), StreamID: "stream-1", Sequence: seq,
		Type: "sample.thing.created.v1", OccurredAt: sseTestOccurredAt, SchemaVersion: 1,
	}
}

// recordedMetrics は、rec へ計上する RealtimeMetrics を作ります。
func recordedMetrics(t *testing.T, rec *testkit.MetricRecorder) *otelmetrics.RealtimeMetrics {
	t.Helper()

	m, err := otelmetrics.NewRealtimeMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return m
}

// metricPoints は、name に計上された点を「{label} value=値」の形で返します。未計上なら nil です。
func metricPoints(t *testing.T, rec *testkit.MetricRecorder, name string) []string {
	t.Helper()

	var (
		points []string
		found  bool
	)
	for line := range strings.Lines(rec.Render(t, "realtime.connections.duration_ms")) {
		if !strings.HasPrefix(line, "  ") {
			fields := strings.Fields(line)
			found = len(fields) > 1 && fields[1] == name

			continue
		}
		if found {
			points = append(points, strings.TrimSpace(line))
		}
	}

	return points
}

// requireClosed は、接続が既に閉じていることを確かめ、閉じた理由を返します。
func requireClosed(t *testing.T, conn *connection) string {
	t.Helper()

	select {
	case <-conn.quit:
		return conn.reason
	default:
		t.Fatal("接続が閉じていない")

		return ""
	}
}

// catchUpLag は、realtime.catchup.lag_ms の件数と合計（ミリ秒）を返します。未計上なら空です。
func catchUpLag(t *testing.T, rec *testkit.MetricRecorder) string {
	t.Helper()

	var got []string
	for _, p := range metricPoints(t, rec, "realtime.catchup.lag_ms") {
		for field := range strings.FieldsSeq(p) {
			if strings.HasPrefix(field, "count=") || strings.HasPrefix(field, "sum=") {
				got = append(got, field)
			}
		}
	}

	return strings.Join(got, " ")
}

// readPage は、took だけ掛けて seqs の event を返す ReadPage です。
func readPage(
	took time.Duration, hasMore bool, seqs ...rt.Sequence,
) func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
	return func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
		time.Sleep(took)
		events := make([]rt.DeliveryEvent, 0, len(seqs))
		for _, seq := range seqs {
			events = append(events, testEvent(seq))
		}

		return events, hasMore, nil
	}
}

// failPage は、took だけ掛けて失敗する ReadPage です。
func failPage(took time.Duration) func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
	return func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
		time.Sleep(took)

		return nil, false, xerrors.Wrap(apperror.ErrUnavailable, "store off")
	}
}

// startFetcher は、fetcher を走らせ、遅れの計測を読み出す記録器と周期の起こし手を返します。
func startFetcher(t *testing.T, f *fetcher) (*testkit.MetricRecorder, *fakeSleeper) {
	t.Helper()

	rec, sleeper := testkit.NewMetricRecorder(t), newFakeSleeper()
	f.metrics, f.sleeper = recordedMetrics(t, rec), sleeper
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go f.run(ctx)

	return rec, sleeper
}

// assertResync は、接続が RESYNC の指示を積んで閉じていることを確かめます。
func assertResync(t *testing.T, conn *connection) {
	t.Helper()

	assert.Equal(t, closeReasonResync, requireClosed(t, conn))
	got, ok := conn.takeControl()
	require.True(t, ok)
	assert.Equal(t, gen.RESYNC, got.Action)
}

// bufferedSequences は、送出を待つ event の位置を、積まれた順に取り出します。
func bufferedSequences(conn *connection) []rt.Sequence {
	var seqs []rt.Sequence
	for {
		select {
		case e := <-conn.events:
			seqs = append(seqs, e.Sequence)
		default:
			return seqs
		}
	}
}

func Test_newConnection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("索引に使う値を保持し buffer を replay の 1 ページ分だけ持つ", func(t *testing.T) {
			t.Parallel()

			conn := newConnection(7, StreamRequest{Subject: "subject-1", Destination: "stream-1", IssuedAt: grantIssuedAt, Cursor: 5})

			assert.Equal(t, uint64(7), conn.id)
			assert.Equal(t, "subject-1", conn.subject)
			assert.Equal(t, rt.StreamID("stream-1"), conn.stream)
			assert.Equal(t, grantIssuedAt, conn.issuedAt)
			assert.Equal(t, connectionBuffer, cap(conn.events))
			conn.wake(5)
			assert.False(t, conn.backlog.waiting(), "client が既に持つ位置の通知は待たせないこと")
		})
	})
}

func Test_connection_closed(t *testing.T) {
	t.Parallel()

	conn := testConn()
	assert.False(t, conn.closed())

	conn.close(closeReasonClientGone)
	assert.True(t, conn.closed())
}

func Test_connection_close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("quit を閉じて理由を記録する", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonRevoked)

			<-conn.quit
			assert.Equal(t, closeReasonRevoked, conn.reason)
		})

		t.Run("2 回目以降の理由は記録されない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonRevoked)
			conn.close(closeReasonCanceled)

			assert.Equal(t, closeReasonRevoked, conn.reason, "最初に閉じると決めた理由が残ること")
		})
	})
}

func Test_connection_closeWith(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示を積んでから閉じ、理由を記録する", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.closeWith(stopControl(), closeReasonRevoked)

			<-conn.quit
			assert.Equal(t, closeReasonRevoked, conn.reason)
			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.STOP, got.Action)
		})

		t.Run("既に閉じている接続には何も積まず理由も変えない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonCanceled)

			conn.closeWith(stopControl(), closeReasonRevoked)

			assert.Equal(t, closeReasonCanceled, conn.reason)
			_, ok := conn.takeControl()
			assert.False(t, ok)
		})
	})
}

func Test_connection_signalControl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示を 1 つ積む", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.signalControl(stopControl())

			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.STOP, got.Action)
		})

		t.Run("既に積まれていれば後から来た指示は捨てる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.signalControl(stopControl())
			conn.signalControl(reconnectControl())

			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.STOP, got.Action, "先に積まれた指示が残ること")

			_, ok = conn.takeControl()
			assert.False(t, ok)
		})
	})
}

func Test_connection_takeControl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("積まれていなければ待たずに false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := testConn().takeControl()

			assert.False(t, ok)
		})
	})
}

func Test_connection_wake(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置を backlog へ加えて合図を送る", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.wake(9)

			assert.Equal(t, rt.Sequence(9), conn.backlog.take().upTo)
			select {
			case <-conn.signal:
			default:
				t.Fatal("合図が送られていない")
			}
		})

		t.Run("後戻りする通知は待っている位置を下げない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.wake(9)
			conn.wake(4)

			assert.Equal(t, rt.Sequence(9), conn.backlog.take().upTo)
		})

		t.Run("重複した通知は合図 1 つへ畳まれ、送信側は詰まらない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.wake(1)
			conn.wake(3)
			conn.wake(3)

			assert.Equal(t, rt.Sequence(3), conn.backlog.take().upTo, "batch を跨いだ通知が最大値へ畳まれること")

			// 合図は cap 1 で、溢れた分は捨てる。queue されると engine の loop が詰まる。
			select {
			case <-conn.signal:
			default:
				t.Fatal("合図が送られていない")
			}
			select {
			case <-conn.signal:
				t.Fatal("合図が queue されている")
			default:
			}
		})
	})
}

func Test_startTicker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sleeper が返るたびに tick を送る", func(t *testing.T) {
			t.Parallel()

			sleeper := newFakeSleeper()
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			ch := startTicker(ctx, sleeper, func() time.Duration { return heartbeatInterval })
			sleeper.tick(t, tickHeartbeat)

			select {
			case <-ch:
			case <-time.After(waitTimeout):
				t.Fatal("tick が届かなかった")
			}
		})

		t.Run("ctx が終わると tick は止まる", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			ch := startTicker(ctx, newFakeSleeper(), func() time.Duration { return heartbeatInterval })
			cancel()

			select {
			case <-ch:
				t.Fatal("ctx 終了後に tick が届いた")
			case <-time.After(50 * time.Millisecond):
			}
		})
	})
}

func Test_jitteredCatchUp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定周期以上、jitter の幅までに収まり、毎回同じ値にはならない", func(t *testing.T) {
			t.Parallel()

			seen := map[time.Duration]struct{}{}
			for range 50 {
				got := jitteredCatchUp()

				require.GreaterOrEqual(t, got, catchUpInterval)
				require.LessOrEqual(t, got, catchUpInterval+catchUpJitter)
				seen[got] = struct{}{}
			}

			// 揺らぎが消えると全接続が同時刻に EventLog を読みに行く。範囲だけでは退化を検出できない。
			assert.Greater(t, len(seen), 1, "50 標本がすべて同値になる確率は事実上ゼロ")
		})
	})
}

func Test_writeFailureReason(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れは追いつけない client として扱う", func(t *testing.T) {
			t.Parallel()

			got := writeFailureReason(xerrors.Wrap(timeoutError{}, "write sse frame"))

			assert.Equal(t, closeReasonSlowClient, got)
		})

		t.Run("それ以外は既に居ない client として扱う", func(t *testing.T) {
			t.Parallel()

			got := writeFailureReason(xerrors.Wrap(apperror.ErrUnavailable, "broken pipe"))

			assert.Equal(t, closeReasonClientGone, got)
		})
	})
}

func Test_contiguousPrefix(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて続いていれば全件を数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 2, contiguousPrefix(4, []rt.DeliveryEvent{testEvent(5), testEvent(6)}))
		})

		t.Run("空なら 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 0, contiguousPrefix(4, nil))
		})

		t.Run("途切れた位置の手前までを数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 1, contiguousPrefix(4, []rt.DeliveryEvent{testEvent(5), testEvent(7), testEvent(8)}))
		})

		t.Run("先頭が続いていなければ 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 0, contiguousPrefix(4, []rt.DeliveryEvent{testEvent(6), testEvent(7)}))
		})
	})
}

func Test_fetcher_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初回 replay を流し込んでから合図を待つ", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 7)
			require.NoError(t, f.sem.Acquire(context.Background(), 1))
			f.holdsSlot = true
			replayer.EXPECT().ReadPage(gomock.Any(), rt.StreamID("stream-1"), rt.Sequence(7)).
				Return([]rt.DeliveryEvent{testEvent(8)}, false, nil)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go f.run(ctx)

			select {
			case got := <-conn.events:
				assert.Equal(t, rt.Sequence(8), got.Sequence)
			case <-time.After(waitTimeout):
				t.Fatal("初回 replay が届かなかった")
			}
		})

		t.Run("初回 replay を終えたら枠を返し、周期 catch-up で読み直して また返す", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			sleeper := newFakeSleeper()
			f.sleeper = sleeper
			require.NoError(t, f.sem.Acquire(context.Background(), 1))
			f.holdsSlot = true
			gomock.InOrder(
				replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).
					Return([]rt.DeliveryEvent{testEvent(1)}, false, nil),
				replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(1)).
					Return([]rt.DeliveryEvent{testEvent(2)}, false, nil),
			)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go f.run(ctx)

			require.Equal(t, rt.Sequence(1), (<-conn.events).Sequence)
			// 初回 replay の枠は読み終えた時点で返る（defer だけに退行すると寿命いっぱい握られる）。
			require.Eventually(t, func() bool { return f.sem.TryAcquire(1) }, waitTimeout, 5*time.Millisecond,
				"初回 replay 直後に枠が返ること")
			f.sem.Release(1)

			sleeper.tick(t, tickCatchUp)

			assert.Equal(t, rt.Sequence(2), (<-conn.events).Sequence)
			assert.Eventually(t, func() bool { return f.sem.TryAcquire(1) }, waitTimeout, 5*time.Millisecond,
				"catch-up が取った枠も返ること")
		})

		t.Run("初回 replay の間に届いた通知の遅れは、通知を受けた時から測る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(2*time.Second, false, 1)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(1)).DoAndReturn(readPage(0, false, 2)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				time.Sleep(time.Second)
				conn.wake(2)
				time.Sleep(time.Second)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=1000", catchUpLag(t, rec))
			})
		})

		t.Run("初回 replay が読んだ通知は記録せず、読み直しもしない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(2*time.Second, false, 1)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				time.Sleep(time.Second)
				conn.wake(1)
				time.Sleep(time.Second)
				synctest.Wait()
				assert.Empty(t, catchUpLag(t, rec))
			})
		})

		t.Run("枠を待った時間も遅れに入る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false, 1)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				require.True(t, f.sem.TryAcquire(1))
				conn.wake(1)
				time.Sleep(time.Second)
				f.sem.Release(1)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=1000", catchUpLag(t, rec))
			})
		})

		t.Run("読んでいる間に届いた通知は、次の一群として測る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(2*time.Second, false, 1)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(1)).DoAndReturn(readPage(0, false, 2)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				conn.wake(1)
				time.Sleep(time.Second)
				conn.wake(2)
				time.Sleep(time.Second)
				synctest.Wait()
				assert.Equal(t, "count=2 sum=3000", catchUpLag(t, rec))
			})
		})

		t.Run("読んでいる間に届き、同じ読み取りで読めた通知は記録しない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(2*time.Second, false, 1, 2)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				conn.wake(1)
				time.Sleep(time.Second)
				conn.wake(2)
				time.Sleep(time.Second)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=2000", catchUpLag(t, rec))
			})
		})

		t.Run("目標に届いた後のページの時間と失敗は、遅れに入らない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(time.Second, true, 1)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(1)).DoAndReturn(failPage(5*time.Second)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				conn.wake(1)
				time.Sleep(6 * time.Second)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=1000", catchUpLag(t, rec))
			})
		})

		t.Run("読み取りに失敗した一群は、届いた周期の読み直しで、最初の通知から測る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(failPage(0)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false, 1)),
				)
				rec, sleeper := startFetcher(t, f)
				synctest.Wait()
				conn.wake(1)
				synctest.Wait()
				assert.Empty(t, catchUpLag(t, rec))
				time.Sleep(3 * time.Second)
				sleeper.tick(t, tickCatchUp)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=3000", catchUpLag(t, rec))
			})
		})

		t.Run("失敗した読み取りの間に届いた通知は前の一群とまとめ、途中まで読めても最初の通知から測る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(failPage(2*time.Second)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false, 1)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(1)).DoAndReturn(readPage(0, false, 2)),
				)
				rec, sleeper := startFetcher(t, f)
				synctest.Wait()
				conn.wake(1)
				time.Sleep(time.Second)
				conn.wake(2)
				time.Sleep(time.Second)
				synctest.Wait()
				assert.Empty(t, catchUpLag(t, rec))
				time.Sleep(time.Second)
				sleeper.tick(t, tickCatchUp)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=3000", catchUpLag(t, rec))
			})
		})

		t.Run("周期の読み直しが枠を待つ間に届いた通知も、受けた時から測り、読み直しは増やさない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false, 1)),
				)
				rec, sleeper := startFetcher(t, f)
				synctest.Wait()
				require.True(t, f.sem.TryAcquire(1))
				sleeper.tick(t, tickCatchUp)
				synctest.Wait()
				conn.wake(1)
				time.Sleep(time.Second)
				f.sem.Release(1)
				synctest.Wait()
				assert.Equal(t, "count=1 sum=1000", catchUpLag(t, rec))
			})
		})

		t.Run("buffer が溢れて届かなかった一群は記録しない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false, 1, 2)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				for range connectionBuffer - 1 {
					conn.events <- testEvent(1)
				}
				conn.wake(2)
				synctest.Wait()
				assert.Equal(t, closeReasonSlowClient, requireClosed(t, conn))
				assert.Empty(t, catchUpLag(t, rec))
			})
		})

		t.Run("欠番で届かなかった一群は記録しない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				conn := testConn()
				f, replayer := testFetcher(t, conn, 0)
				gomock.InOrder(
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false)),
					replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).DoAndReturn(readPage(0, false, 1, 3)),
				)
				rec, _ := startFetcher(t, f)
				synctest.Wait()
				conn.wake(3)
				synctest.Wait()
				assert.Empty(t, catchUpLag(t, rec))
				assertResync(t, conn)
			})
		})
	})
}

func Test_fetcher_awaitTrigger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("周期 catch-up は追いついていても読み直す", func(t *testing.T) {
			t.Parallel()

			f, _ := testFetcher(t, testConn(), 5)
			catchUp := make(chan struct{}, 1)
			catchUp <- struct{}{}

			trigger, ok := f.awaitTrigger(context.Background(), catchUp)

			assert.True(t, ok)
			assert.Equal(t, triggerCatchUp, trigger)
		})

		t.Run("追いついている wakeup では読み直さない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 5)
			conn.wake(5)

			// 追いついた合図では戻らないので、戻る契機は ctx の終了だけになる。
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			t.Cleanup(cancel)

			_, ok := f.awaitTrigger(ctx, nil)

			assert.False(t, ok)
		})

		t.Run("追いついていない wakeup では読み直す", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 5)
			conn.wake(6)

			trigger, ok := f.awaitTrigger(context.Background(), nil)

			assert.True(t, ok)
			assert.Equal(t, triggerWakeup, trigger)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が閉じられていれば false を返す", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 5)
			conn.close(closeReasonDraining)

			_, ok := f.awaitTrigger(context.Background(), nil)

			assert.False(t, ok)
		})
	})
}

func Test_fetcher_drainPages(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続きがある間は読み進める", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			gomock.InOrder(
				replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(0)).
					Return([]rt.DeliveryEvent{testEvent(1)}, true, nil),
				replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(1)).
					Return([]rt.DeliveryEvent{testEvent(2)}, false, nil),
			)

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Equal(t, rt.Sequence(2), f.fetched)
			assert.Len(t, conn.events, 2)
		})

		t.Run("読むものが無ければ何もしない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 3)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(3)).Return(nil, false, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Equal(t, rt.Sequence(3), f.fetched)
			assert.Empty(t, conn.events)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("EventLog が読めなくても接続は閉じない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil, false, xerrors.Wrap(apperror.ErrUnavailable, "store off"))

			f.drainPages(context.Background(), triggerCatchUp)

			select {
			case <-conn.quit:
				t.Fatal("依存の不調で接続を閉じてはいけない（回復が再接続の嵐になる）")
			default:
			}
		})

		t.Run("EventLog が読めなければ、stream とエラーを Warn に出し、subject は出さない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			log, logs := logging.NewObservedTestLogger(t)
			f.log = log
			errRead := xerrors.Wrap(apperror.ErrUnavailable, "store off")
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, false, errRead)

			f.drainPages(context.Background(), triggerCatchUp)

			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			assert.Equal(t, "warn", entry.Level.String())
			fields := entry.ContextMap()
			assert.Equal(t, "stream-1", fields[logging.StreamIDKey])
			assert.Equal(t, errRead.Error(), fields[logging.ErrorKey])
			for key, value := range fields {
				assert.NotContains(t, value, testRequest.Subject, key)
			}
		})

		t.Run("cursor の続きが無ければ RESYNC を積んで閉じる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 3)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(3)).
				Return([]rt.DeliveryEvent{testEvent(9)}, false, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			<-conn.quit
			assert.Equal(t, closeReasonResync, conn.reason)
			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.RESYNC, got.Action)
			assert.Equal(t, gen.CURSORTOOOLD, got.Reason)
		})

		t.Run("ページの途中に欠番があれば、手前までを入れて RESYNC で閉じ、続きを読まない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(13)}, true, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assertResync(t, conn)
			assert.Equal(t, []rt.Sequence{11}, bufferedSequences(conn))
			assert.Equal(t, rt.Sequence(11), f.fetched)
			assert.Equal(t, []string{`{trigger=STRING:"catchup"} value=1`}, metricPoints(t, rec, "realtime.replay.events"))
		})

		t.Run("次のページの先頭が欠番なら、前のページまでを入れて RESYNC で閉じる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(12)}, true, nil)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(12)).
				Return([]rt.DeliveryEvent{testEvent(14)}, false, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assertResync(t, conn)
			assert.Equal(t, []rt.Sequence{11, 12}, bufferedSequences(conn))
			assert.Equal(t, rt.Sequence(12), f.fetched)
			assert.Equal(t, []string{`{trigger=STRING:"catchup"} value=2`}, metricPoints(t, rec, "realtime.replay.events"))
		})

		t.Run("同じ位置の event が重なっていれば、その手前で RESYNC で閉じる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(11), testEvent(12)}, false, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assertResync(t, conn)
			assert.Equal(t, []rt.Sequence{11}, bufferedSequences(conn))
			assert.Equal(t, rt.Sequence(11), f.fetched)
			assert.Equal(t, []string{`{trigger=STRING:"catchup"} value=1`}, metricPoints(t, rec, "realtime.replay.events"))
		})

		t.Run("位置が逆順なら、その手前で RESYNC で閉じる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(12), testEvent(10)}, false, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assertResync(t, conn)
			assert.Equal(t, []rt.Sequence{11, 12}, bufferedSequences(conn))
			assert.Equal(t, rt.Sequence(12), f.fetched)
			assert.Equal(t, []string{`{trigger=STRING:"catchup"} value=2`}, metricPoints(t, rec, "realtime.replay.events"))
		})

		t.Run("手前までで buffer をちょうど使い切っても、理由は RESYNC になる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			for range connectionBuffer - 1 {
				conn.events <- testEvent(1)
			}
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(13)}, false, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assertResync(t, conn)
			assert.Equal(t, rt.Sequence(11), f.fetched)
		})

		t.Run("欠番の手前で buffer が溢れたら、入れた分だけを数えて slow_client で閉じ、続きを読まない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			for range connectionBuffer - 1 {
				conn.events <- testEvent(1)
			}
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(12), testEvent(14)}, true, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Equal(t, closeReasonSlowClient, requireClosed(t, conn))
			assert.Equal(t, rt.Sequence(11), f.fetched)
			assert.Equal(t, []string{`{trigger=STRING:"catchup"} value=1`}, metricPoints(t, rec, "realtime.replay.events"))
		})

		t.Run("続きがあるページで buffer が溢れたら、次のページを読まない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 10)
			for range connectionBuffer - 1 {
				conn.events <- testEvent(1)
			}
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), rt.Sequence(10)).
				Return([]rt.DeliveryEvent{testEvent(11), testEvent(12)}, true, nil)

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Equal(t, closeReasonSlowClient, requireClosed(t, conn))
			assert.Equal(t, rt.Sequence(11), f.fetched)
		})

		t.Run("接続が終わって取り消された読み取りは、失敗に数えず Warn も出さない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			f.log = mock_logging.NewMockLogger(gomock.NewController(t))
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
					conn.close(closeReasonRevoked)

					return nil, false, xerrors.Wrap(apperror.ErrCanceled, "read")
				})

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Empty(t, metricPoints(t, rec, "realtime.replay.failures"))
		})

		t.Run("接続が終わっても、依存に届かない失敗は数える", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
					conn.close(closeReasonRevoked)

					return nil, false, xerrors.Wrap(apperror.ErrUnavailable, "read")
				})

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Equal(t, []string{"{} value=1"}, metricPoints(t, rec, "realtime.replay.failures"))
		})

		t.Run("接続が開いている間の取り消しは、失敗に数える", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, replayer := testFetcher(t, conn, 0)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, rt.StreamID, rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
					return nil, false, xerrors.Wrap(apperror.ErrCanceled, "read")
				})

			f.drainPages(context.Background(), triggerCatchUp)

			assert.Equal(t, []string{"{} value=1"}, metricPoints(t, rec, "realtime.replay.failures"))
		})
	})
}

func Test_fetcher_settle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("目標の位置に届いたら、一群につき 1 度だけ記録する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				f, _ := testFetcher(t, testConn(), 6)
				rec := testkit.NewMetricRecorder(t)
				f.metrics = recordedMetrics(t, rec)
				f.catchingUp = wakeupBatch{upTo: 6, since: time.Now()}
				time.Sleep(time.Second)

				f.settle(context.Background())
				f.settle(context.Background())

				assert.Equal(t, "count=1 sum=1000", catchUpLag(t, rec))
			})
		})

		t.Run("目標の手前なら記録せず、一群を持ち続ける", func(t *testing.T) {
			t.Parallel()

			f, _ := testFetcher(t, testConn(), 5)
			rec := testkit.NewMetricRecorder(t)
			f.metrics = recordedMetrics(t, rec)
			batch := wakeupBatch{upTo: 6, since: time.Now()}
			f.catchingUp = batch

			f.settle(context.Background())

			assert.Empty(t, catchUpLag(t, rec))
			assert.Equal(t, batch, f.catchingUp)
		})
	})
}

func Test_fetcher_interrupted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が閉じた後の取り消しは true を返す", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 0)
			conn.close(closeReasonDraining)

			assert.True(t, f.interrupted(context.Background(), apperror.ErrCanceled))
		})

		t.Run("要求が終わった後の取り消しは true を返す", func(t *testing.T) {
			t.Parallel()

			f, _ := testFetcher(t, testConn(), 0)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			assert.True(t, f.interrupted(ctx, apperror.ErrCanceled))
		})

		t.Run("接続が続いている間の取り消しは false を返す", func(t *testing.T) {
			t.Parallel()

			f, _ := testFetcher(t, testConn(), 0)

			assert.False(t, f.interrupted(context.Background(), apperror.ErrCanceled))
		})

		t.Run("取り消し以外の失敗は、接続が閉じていても false を返す", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 0)
			conn.close(closeReasonDraining)

			assert.False(t, f.interrupted(context.Background(), apperror.ErrUnavailable))
		})
	})
}

func Test_fetcher_push(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("buffer へ入れた分だけ位置が進む", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 0)

			assert.Equal(t, 2, f.push([]rt.DeliveryEvent{testEvent(1), testEvent(2)}))
			assert.Equal(t, rt.Sequence(2), f.fetched)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("buffer が溢れたら RETRY_LATER を積んで閉じる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 0)
			events := make([]rt.DeliveryEvent, 0, connectionBuffer+1)
			for i := range connectionBuffer + 1 {
				events = append(events, testEvent(rt.Sequence(i+1)))
			}

			assert.Less(t, f.push(events), len(events))

			<-conn.quit
			assert.Equal(t, closeReasonSlowClient, conn.reason)
			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.RETRYLATER, got.Action)
		})

		t.Run("閉じられた接続へは buffer が空いていても入れない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 0)
			conn.close(closeReasonDraining)
			events := make([]rt.DeliveryEvent, 0, connectionBuffer)
			for i := range connectionBuffer {
				events = append(events, testEvent(rt.Sequence(i+1)))
			}

			assert.Equal(t, 0, f.push(events))
			assert.Equal(t, rt.Sequence(0), f.fetched)
			assert.Empty(t, conn.events)
		})

		t.Run("閉じられた接続の満杯の buffer では閉じた理由を変えない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			f, _ := testFetcher(t, conn, 0)
			conn.close(closeReasonDraining)
			for range connectionBuffer {
				conn.events <- testEvent(1)
			}

			assert.Equal(t, 0, f.push([]rt.DeliveryEvent{testEvent(1)}))
			assert.Equal(t, closeReasonDraining, conn.reason, "閉じた理由が上書きされないこと")
		})
	})
}

func Test_fetcher_releaseSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持していた枠を返し 2 度目は何もしない", func(t *testing.T) {
			t.Parallel()

			f, _ := testFetcher(t, testConn(), 0)
			require.NoError(t, f.sem.Acquire(context.Background(), 1))
			f.holdsSlot = true

			f.releaseSlot()
			f.releaseSlot()

			assert.True(t, f.sem.TryAcquire(1), "枠がちょうど 1 本返っていること")
		})
	})
}

func Test_reconnectControl(t *testing.T) {
	t.Parallel()

	got := reconnectControl()

	assert.Equal(t, gen.RECONNECT, got.Action)
	assert.Equal(t, gen.SERVERDRAINING, got.Reason)
}

func Test_retryLaterControl(t *testing.T) {
	t.Parallel()

	got := retryLaterControl()

	assert.Equal(t, gen.RETRYLATER, got.Action)
	assert.Equal(t, gen.TEMPORARILYOVERLOADED, got.Reason)
	require.NotNil(t, got.RetryAfterMs)
	assert.Equal(t, int(retryAfterHint.Milliseconds()), *got.RetryAfterMs, "ヘッダの秒とミリ秒で同じ目安を使うこと")
}

func Test_reauthenticateControl(t *testing.T) {
	t.Parallel()

	got := reauthenticateControl()

	assert.Equal(t, gen.REAUTHENTICATE, got.Action)
	assert.Equal(t, gen.AUTHREFRESHREQUIRED, got.Reason)
}

func Test_resyncControl(t *testing.T) {
	t.Parallel()

	got := resyncControl()

	assert.Equal(t, gen.RESYNC, got.Action)
	assert.Equal(t, gen.CURSORTOOOLD, got.Reason)
}

func Test_stopControl(t *testing.T) {
	t.Parallel()

	got := stopControl()

	assert.Equal(t, gen.STOP, got.Action)
	assert.Equal(t, gen.AUTHORIZATIONREVOKED, got.Reason)
}

package stream

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	"go-boilerplate/pkg/xerrors"
)

// testRequest は、検証を通った接続の要求です。
var testRequest = StreamRequest{Subject: "subject-1", Destination: "stream-1", Scope: "read", Cursor: 0}

// fakeFanoutHealth は、fan-out の縮退を試験から切り替えるための受け口です。
type fakeFanoutHealth struct{ degraded atomic.Bool }

func (f *fakeFanoutHealth) FanoutDegraded() bool { return f.degraded.Load() }

// testRegistry は、mock の Replayer と合図待ちの Sleeper を持つ registry を作ります。
func testRegistry(t *testing.T, set Settings) (*Registry, *mock_ucrealtime.MockReplayer, *fakeSleeper) {
	t.Helper()

	reg, replayer, sleeper, _ := testRegistryWithHealth(t, set)

	return reg, replayer, sleeper
}

// testRegistryWithHealth は、fan-out の縮退を切り替えられる registry を作ります。
func testRegistryWithHealth(
	t *testing.T, set Settings,
) (*Registry, *mock_ucrealtime.MockReplayer, *fakeSleeper, *fakeFanoutHealth) {
	t.Helper()

	replayer := mock_ucrealtime.NewMockReplayer(gomock.NewController(t))
	sleeper := newFakeSleeper()
	health := &fakeFanoutHealth{}
	reg := NewRegistry(replayer, sleeper, logging.NewTestLogger(t), observability.NewNoopTracerFactory(t),
		otelmetrics.NewNoopRealtimeMetrics(t), health, set)

	return reg, replayer, sleeper, health
}

// recordedRegistry は、計測を読み出せる registry を作ります。replay の枠は 1 本だけです。
func recordedRegistry(t *testing.T) (*Registry, *testkit.MetricRecorder) {
	t.Helper()

	reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
	rec := testkit.NewMetricRecorder(t)
	reg.metrics = recordedMetrics(t, rec)

	return reg, rec
}

// callStream は、Stream を直接呼びます。確定前に断られる経路の検証に使います。
func callStream(t *testing.T, reg *Registry) (*httptest.ResponseRecorder, error) {
	t.Helper()

	rec := httptest.NewRecorder()

	return rec, reg.Stream(testEchoContext(context.Background(), rec), testRequest)
}

func testEchoContext(ctx context.Context, rec *httptest.ResponseRecorder) *echo.Context {
	return echo.New().NewContext(httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/streams/stream-1", nil), rec)
}

// assertRefusedBeforeCommit は、レスポンスを確定せず、接続を索引に残していないことを確かめます。
func assertRefusedBeforeCommit(t *testing.T, reg *Registry, rec *testkit.MetricRecorder, res *httptest.ResponseRecorder) {
	t.Helper()

	assert.False(t, res.Flushed, "レスポンスを確定していないこと")
	assert.Empty(t, metricPoints(t, rec, "realtime.connections.accepted"))
	assert.Equal(t, []string{"{} value=0"}, metricPoints(t, rec, "realtime.connections.active"))
	assert.Empty(t, reg.conns)
	assert.Empty(t, reg.byStream)
	assert.Empty(t, reg.bySubject)
}

// assertOneFreeSlot は、replay の枠がちょうど 1 本空いていることを確かめます。
func assertOneFreeSlot(t *testing.T, reg *Registry) {
	t.Helper()

	require.True(t, reg.sem.TryAcquire(1), "枠が返っていること")
	assert.False(t, reg.sem.TryAcquire(1), "枠を二重に返していないこと")
}

// serveStream は、Stream を実 network 上で駆動し、client 側の読み手を返します。
// SSE を読み続けるため client 側に timeout は設けません。
func serveStream(t *testing.T, reg *Registry) *bufio.Reader {
	t.Helper()

	finished := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
		defer close(finished)
		e := echo.New()
		//nolint:contextcheck // echo.Context が内包する request の context をそのまま運ぶため
		_ = reg.Stream(e.NewContext(r, res), testRequest)
	}))

	res := doStreamRequest(t, srv)
	t.Cleanup(func() {
		_ = res.Body.Close()
		srv.Close()
		<-finished
	})

	return bufio.NewReader(res.Body)
}

// doStreamRequest は、srv へ 1 本繋いでレスポンスを返します。
func doStreamRequest(t *testing.T, srv *httptest.Server) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	res, err := srv.Client().Do(req)
	require.NoError(t, err)

	return res
}

// readLine は、1 行読みます。届かなければテストを落とします。
func readLine(t *testing.T, r *bufio.Reader) string {
	t.Helper()

	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- result{line: line, err: err}
	}()

	select {
	case got := <-ch:
		require.NoError(t, got.err)

		return got.line
	case <-time.After(waitTimeout):
		t.Fatal("SSE の行が届かなかった")

		return ""
	}
}

func TestNewRegistry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ゼロ値の設定は既定値に寄る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})

			assert.Equal(t, DefaultMaxConnections, reg.set.MaxConnections)
			assert.Equal(t, DefaultReplayConcurrency, reg.set.ReplayConcurrency)
		})

		t.Run("replay の枠は設定した本数だけ確保される", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})

			require.True(t, reg.sem.TryAcquire(1))
			assert.False(t, reg.sem.TryAcquire(1), "枠が 1 本しか無いこと")
		})
	})
}

func TestRegistry_Stream(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確定後に cursor より後ろの event を書く", func(t *testing.T) {
			t.Parallel()

			reg, replayer, _ := testRegistry(t, Settings{})
			replayer.EXPECT().ReadPage(gomock.Any(), rt.StreamID("stream-1"), rt.Sequence(0)).
				Return([]rt.DeliveryEvent{testEvent(1)}, false, nil)
			replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil, false, nil).AnyTimes()

			r := serveStream(t, reg)

			assert.Equal(t, "id: 1\n", readLine(t, r))
		})

		t.Run("初回 replay を読んでいる間に要求が終われば、読み取りを取り消し、枠を返して索引から外す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, replayer, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
				rec := testkit.NewMetricRecorder(t)
				reg.metrics = recordedMetrics(t, rec)
				replayer.EXPECT().ReadPage(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(ctx context.Context, _ rt.StreamID, _ rt.Sequence) ([]rt.DeliveryEvent, bool, error) {
						<-ctx.Done()

						return nil, false, xerrors.Wrap(apperror.ErrCanceled, "read")
					})
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				req := testRequest
				req.Resumed = true
				result := make(chan error, 1)
				go func() { result <- reg.Stream(testEchoContext(ctx, httptest.NewRecorder()), req) }()

				synctest.Wait()
				assert.False(t, reg.sem.TryAcquire(1), "読んでいる間は枠を持つこと")
				assert.Len(t, reg.snapshot(), 1)

				cancel()
				synctest.Wait()

				require.NoError(t, <-result)
				assertOneFreeSlot(t, reg)
				assert.Empty(t, reg.conns)
				assert.Empty(t, reg.byStream)
				assert.Empty(t, reg.bySubject)
				assert.Equal(t, []string{"{} value=1"}, metricPoints(t, rec, "realtime.connections.accepted"))
				assert.Equal(t, []string{"{} value=1"}, metricPoints(t, rec, "realtime.connections.reconnects"))
				assert.Equal(t, []string{`{trigger=STRING:"initial"} value=1`}, metricPoints(t, rec, "realtime.replay.executions"))
				assert.Equal(t, []string{"{} value=0"}, metricPoints(t, rec, "realtime.replay.in_flight"))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続数の上限に達していれば確定前に断り Retry-After を添える", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{MaxConnections: 1})
			_, err := reg.register(testRequest)
			require.NoError(t, err)

			rec, err := callStream(t, reg)

			require.ErrorIs(t, err, ErrConnectionCapacity)
			assert.Equal(t, "5", rec.Header().Get("Retry-After"))
			assert.Empty(t, rec.Body.String(), "レスポンスを確定していないこと")
		})

		t.Run("初回 replay の枠が空かなければ、待ち切ってから確定前に断る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, rec := recordedRegistry(t)
				require.True(t, reg.sem.TryAcquire(1))
				startedAt := time.Now()

				res, err := callStream(t, reg)

				require.ErrorIs(t, err, ErrReplayAdmission)
				assert.Equal(t, admissionWait, time.Since(startedAt))
				assert.Equal(t, "5", res.Header().Get("Retry-After"))
				assert.Equal(t, []string{"{} value=1"}, metricPoints(t, rec, "realtime.replay.admission_timeouts"))
				assert.Equal(t, []string{`{reason=STRING:"admission"} value=1`}, metricPoints(t, rec, "realtime.connections.rejected"))
				assert.Equal(t, []string{`{reason=STRING:"admission"} value=1`}, metricPoints(t, rec, "realtime.connections.closed"))
				assertRefusedBeforeCommit(t, reg, rec, res)
			})
		})

		t.Run("枠を待つ間に client が切断したら、拒否にも時間切れにも数えない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, rec := recordedRegistry(t)
				require.True(t, reg.sem.TryAcquire(1))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				startedAt := time.Now()
				go func() {
					synctest.Wait()
					cancel()
				}()

				res := httptest.NewRecorder()
				err := reg.Stream(testEchoContext(ctx, res), testRequest)

				require.ErrorIs(t, err, apperror.ErrCanceled)
				assert.Zero(t, time.Since(startedAt), "枠を待ち続けないこと")
				assert.Empty(t, res.Header().Get("Retry-After"))
				assert.Empty(t, metricPoints(t, rec, "realtime.replay.admission_timeouts"))
				assert.Empty(t, metricPoints(t, rec, "realtime.connections.rejected"))
				assert.Equal(t, []string{`{reason=STRING:"canceled"} value=1`}, metricPoints(t, rec, "realtime.connections.closed"))
				assertRefusedBeforeCommit(t, reg, rec, res)
				reg.sem.Release(1)
				assertOneFreeSlot(t, reg)
			})
		})

		t.Run("枠を待つ間に停止に入ったら、停止中の拒否として断る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, rec := recordedRegistry(t)
				require.True(t, reg.sem.TryAcquire(1))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				startedAt := time.Now()
				go func() {
					synctest.Wait()
					_ = reg.Drain(ctx)
				}()

				res := httptest.NewRecorder()
				err := reg.Stream(testEchoContext(ctx, res), testRequest)

				require.ErrorIs(t, err, ErrDraining)
				assert.Zero(t, time.Since(startedAt), "枠を待ち続けないこと")
				assert.Equal(t, "5", res.Header().Get("Retry-After"))
				assert.Empty(t, metricPoints(t, rec, "realtime.replay.admission_timeouts"))
				assert.Equal(t, []string{`{reason=STRING:"draining"} value=1`}, metricPoints(t, rec, "realtime.connections.rejected"))
				assert.Equal(t, []string{`{reason=STRING:"draining"} value=1`}, metricPoints(t, rec, "realtime.connections.closed"))
				assertRefusedBeforeCommit(t, reg, rec, res)
				reg.sem.Release(1)
				assertOneFreeSlot(t, reg)
			})
		})

		t.Run("枠を待つ間に失効したら、再試行を促さずに断る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, rec := recordedRegistry(t)
				require.True(t, reg.sem.TryAcquire(1))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				startedAt := time.Now()
				go func() {
					synctest.Wait()
					reg.Revoke(ctx, "subject-1", "stream-1")
				}()

				res := httptest.NewRecorder()
				err := reg.Stream(testEchoContext(ctx, res), testRequest)

				require.ErrorIs(t, err, ucrealtime.ErrTicketInvalid)
				assert.Zero(t, time.Since(startedAt), "枠を待ち続けないこと")
				assert.Empty(t, res.Header().Get("Retry-After"))
				assert.Empty(t, metricPoints(t, rec, "realtime.replay.admission_timeouts"))
				assert.Empty(t, metricPoints(t, rec, "realtime.connections.rejected"))
				assert.Equal(t, []string{`{reason=STRING:"revoked"} value=1`}, metricPoints(t, rec, "realtime.connections.closed"))
				assertRefusedBeforeCommit(t, reg, rec, res)
				reg.sem.Release(1)
				assertOneFreeSlot(t, reg)
			})
		})

		t.Run("再検証の間に失効したら、枠が空いていても確定しない", func(t *testing.T) {
			t.Parallel()

			reg, rec := recordedRegistry(t)
			in := testRequest
			in.Revalidate = func(ctx context.Context) error {
				reg.Revoke(ctx, in.Subject, in.Destination)

				return nil
			}
			res := httptest.NewRecorder()

			err := reg.Stream(testEchoContext(context.Background(), res), in)

			require.ErrorIs(t, err, ucrealtime.ErrTicketInvalid)
			assertRefusedBeforeCommit(t, reg, rec, res)
			assertOneFreeSlot(t, reg)
		})

		t.Run("再検証の間に停止に入ったら、枠が空いていても確定しない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, rec := recordedRegistry(t)
				in := testRequest
				in.Revalidate = func(ctx context.Context) error {
					go func() { _ = reg.Drain(ctx) }()
					synctest.Wait()

					return nil
				}
				res := httptest.NewRecorder()

				err := reg.Stream(testEchoContext(context.Background(), res), in)

				require.ErrorIs(t, err, ErrDraining)
				assert.Equal(t, "5", res.Header().Get("Retry-After"))
				assertRefusedBeforeCommit(t, reg, rec, res)
				assertOneFreeSlot(t, reg)
			})
		})

		t.Run("登録の直後に ticket が無効なら確定前に断る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/stream-1", nil)
			rec := httptest.NewRecorder()
			in := testRequest
			indexed := 0
			in.Revalidate = func(context.Context) error {
				reg.mu.Lock()
				defer reg.mu.Unlock()
				indexed = len(reg.bySubject[in.Subject])

				return ucrealtime.ErrTicketInvalid
			}

			err := reg.Stream(e.NewContext(req, rec), in)

			require.ErrorIs(t, err, ucrealtime.ErrTicketInvalid)
			assert.Equal(t, 1, indexed, "確かめ直す時点で、失効の通知が接続を見つけられること")
			assert.Empty(t, rec.Header().Get("Retry-After"), "無効な ticket に再試行を促さないこと")
			assert.Empty(t, rec.Body.String(), "レスポンスを確定していないこと")
			assert.Empty(t, reg.conns, "断った接続は索引に残さないこと")
		})

		t.Run("登録の直後に ticket を確かめられなければ確定前に断り Retry-After を添える", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/stream-1", nil)
			rec := httptest.NewRecorder()
			in := testRequest
			in.Revalidate = func(context.Context) error { return apperror.ErrUnavailable }

			err := reg.Stream(e.NewContext(req, rec), in)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, "5", rec.Header().Get("Retry-After"))
			assert.Empty(t, rec.Body.String(), "レスポンスを確定していないこと")
			assert.Empty(t, reg.conns, "断った接続は索引に残さないこと")
		})

		t.Run("停止に入っていれば新規接続を受け付けない", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			reg.startDraining()

			_, err := callStream(t, reg)

			require.ErrorIs(t, err, ErrDraining)
		})

		t.Run("fan-out が不調なら確定前に断り Retry-After を返す", func(t *testing.T) {
			t.Parallel()

			reg, _, _, health := testRegistryWithHealth(t, Settings{})
			health.degraded.Store(true)

			rec, err := callStream(t, reg)

			require.ErrorIs(t, err, ErrDegraded)
			assert.Equal(t, "5", rec.Header().Get("Retry-After"))
			assert.Empty(t, rec.Body.String(), "レスポンスを確定していないこと")
		})

		t.Run("fan-out が健全へ戻れば再び受け付ける", func(t *testing.T) {
			t.Parallel()

			reg, _, _, health := testRegistryWithHealth(t, Settings{})
			health.degraded.Store(true)
			_, err := reg.register(testRequest)
			require.ErrorIs(t, err, ErrDegraded)

			// 縮退が片道だと、一時的な不調のあと接続を受け付けられないままになる。
			health.degraded.Store(false)

			conn, err := reg.register(testRequest)

			require.NoError(t, err)
			assert.NotNil(t, conn)
		})
	})
}

func TestRegistry_Wake(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その stream の接続にだけ位置を伝える", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			target, err := reg.register(testRequest)
			require.NoError(t, err)
			other, err := reg.register(StreamRequest{Subject: "subject-2", Destination: "stream-2"})
			require.NoError(t, err)

			reg.Wake(context.Background(), "stream-1", 12)

			assert.Equal(t, rt.Sequence(12), target.backlog.take().upTo)
			assert.False(t, other.backlog.waiting(), "別 stream の接続は起こさないこと")
		})

		t.Run("繋がっていない stream への通知は何も起こさない", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})

			assert.NotPanics(t, func() { reg.Wake(context.Background(), "stream-unknown", 1) })
		})
	})
}

func TestRegistry_Revoke(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その subject の該当 destination だけを STOP で閉じる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			revoked, err := reg.register(testRequest)
			require.NoError(t, err)
			kept, err := reg.register(StreamRequest{Subject: "subject-1", Destination: "stream-2"})
			require.NoError(t, err)

			reg.Revoke(context.Background(), "subject-1", "stream-1")

			<-revoked.quit
			assert.Equal(t, closeReasonRevoked, revoked.reason)
			got, ok := revoked.takeControl()
			require.True(t, ok)
			assert.Equal(t, "STOP", string(got.Action))

			select {
			case <-kept.quit:
				t.Fatal("同じ subject でも destination が違う接続は閉じないこと")
			default:
			}
		})
	})
}

func TestRegistry_snapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取った後に接続が外れても、写しは変わらない", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn, err := reg.register(testRequest)
			require.NoError(t, err)

			got := reg.snapshot()
			reg.unregister(context.Background(), conn)

			assert.Equal(t, map[uint64]*connection{conn.id: conn}, got)
		})

		t.Run("接続の登録と解除が並行していても、写しを取れる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			kept, err := reg.register(testRequest)
			require.NoError(t, err)

			var (
				churn    sync.WaitGroup
				churnErr error
			)
			churn.Go(func() {
				for range 100 {
					conn, err := reg.register(testRequest)
					if err != nil {
						churnErr = err

						return
					}

					reg.unregister(context.Background(), conn)
				}
			})

			for range 100 {
				assert.Contains(t, reg.snapshot(), kept.id)
			}

			churn.Wait()
			require.NoError(t, churnErr)
		})
	})
}

func TestRegistry_Drain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が無ければ即座に終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})

			require.NoError(t, reg.Drain(context.Background()))
		})

		t.Run("RECONNECT を積んで閉じ、終わるまで待つ", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn, err := reg.register(testRequest)
			require.NoError(t, err)
			go func() {
				<-conn.quit
				reg.unregister(context.Background(), conn)
			}()

			require.NoError(t, reg.Drain(context.Background()))

			assert.Equal(t, closeReasonDraining, conn.reason)
			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, "RECONNECT", string(got.Action))
		})

		t.Run("通知を積んで閉じても、接続が索引から外れるまでは戻らない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, _, _ := testRegistry(t, Settings{})
				conn, err := reg.register(testRequest)
				require.NoError(t, err)
				result := make(chan error, 1)
				go func() { result <- reg.Drain(context.Background()) }()

				synctest.Wait()
				assert.Equal(t, closeReasonDraining, requireClosed(t, conn))
				assert.Empty(t, result, "接続の終わりを待つこと")

				reg.unregister(context.Background(), conn)
				synctest.Wait()

				require.Len(t, result, 1)
				require.NoError(t, <-result)
			})
		})

		t.Run("猶予を超えたら残りを諦めて返る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			_, err := reg.register(testRequest)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			t.Cleanup(cancel)

			require.NoError(t, reg.Drain(ctx), "閉じ切れなくても HTTP shutdown を待たせないこと")
		})

		t.Run("停止後は新規接続を受け付けない", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			require.NoError(t, reg.Drain(context.Background()))

			_, err := reg.register(testRequest)

			require.ErrorIs(t, err, ErrDraining)
		})
	})
}

func TestRegistry_pump(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("buffer の event を書き、積まれた指示を送って終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn := testConn()
			conn.events <- testEvent(1)

			finished := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
				defer close(finished)
				w := newSSEWriter(res, writeDeadline)
				// handler goroutine では require を使えない（testifylint go-require）。
				if !assert.NoError(t, w.commit()) {
					return
				}
				reg.pump(r.Context(), conn, w)
			}))
			res := doStreamRequest(t, srv)
			t.Cleanup(func() { _ = res.Body.Close(); srv.Close() })
			r := bufio.NewReader(res.Body)

			assert.Equal(t, "id: 1\n", readLine(t, r))
			assert.Contains(t, readLine(t, r), `"sequence":"1"`)
			assert.Equal(t, "\n", readLine(t, r), "フレームは空行で終わること")

			conn.closeWith(stopControl(), closeReasonRevoked)

			assert.Equal(t, "event: control\n", readLine(t, r))
			<-finished
		})

		t.Run("指示が積まれていれば、buffer に event があっても指示だけを送って終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			// 優先が無ければ select が無作為に選ぶので、1 本では event が先に出ないことがある。
			const conns = 64

			body, err := captureSSE(t, func(w *sseWriter) error {
				for range conns {
					conn := testConn()
					conn.events <- testEvent(1)
					conn.closeWith(stopControl(), closeReasonRevoked)
					reg.pump(t.Context(), conn, w)
				}

				return nil
			})
			require.NoError(t, err)

			assert.Equal(t, conns, strings.Count(body, "event: control\n"))
			assert.NotContains(t, body, "id: ")
		})

		t.Run("heartbeat の周期で id を持たない comment を書く", func(t *testing.T) {
			t.Parallel()

			reg, _, sleeper := testRegistry(t, Settings{})
			conn := testConn()

			finished := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
				defer close(finished)
				w := newSSEWriter(res, writeDeadline)
				// handler goroutine では require を使えない（testifylint go-require）。
				if !assert.NoError(t, w.commit()) {
					return
				}
				reg.pump(r.Context(), conn, w)
			}))
			res := doStreamRequest(t, srv)
			t.Cleanup(func() { conn.close(closeReasonCanceled); _ = res.Body.Close(); srv.Close(); <-finished })
			r := bufio.NewReader(res.Body)

			sleeper.tick(t, tickHeartbeat)

			assert.Equal(t, ": heartbeat\n", readLine(t, r))
		})

		t.Run("寿命に達したら REAUTHENTICATE を送って終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, sleeper := testRegistry(t, Settings{})
			conn := testConn()

			finished := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
				defer close(finished)
				w := newSSEWriter(res, writeDeadline)
				// handler goroutine では require を使えない（testifylint go-require）。
				if !assert.NoError(t, w.commit()) {
					return
				}
				reg.pump(r.Context(), conn, w)
			}))
			res := doStreamRequest(t, srv)
			t.Cleanup(func() { _ = res.Body.Close(); srv.Close() })
			r := bufio.NewReader(res.Body)

			sleeper.tick(t, tickLifetime)

			assert.Equal(t, "event: control\n", readLine(t, r))
			assert.Contains(t, readLine(t, r), "AUTH_REFRESH_REQUIRED")
			<-finished
			assert.Equal(t, closeReasonLifetime, conn.reason)
		})
	})
}

func TestRegistry_writeOrClose(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けていれば続ける", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn := testConn()

			assert.True(t, reg.writeOrClose(conn, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れは追いつけない client として閉じる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn := testConn()

			assert.False(t, reg.writeOrClose(conn, timeoutError{}))
			assert.Equal(t, closeReasonSlowClient, conn.reason)
		})
	})
}

func TestRegistry_register(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("stream と subject の両方の索引に載る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})

			conn, err := reg.register(testRequest)

			require.NoError(t, err)
			assert.Len(t, reg.byStream["stream-1"], 1)
			assert.Len(t, reg.bySubject["subject-1"], 1)
			assert.Equal(t, conn, reg.conns[conn.id])
		})

		t.Run("接続ごとに違う番号が振られる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			first, err := reg.register(testRequest)
			require.NoError(t, err)
			second, err := reg.register(testRequest)
			require.NoError(t, err)

			assert.NotEqual(t, first.id, second.id)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限に達していれば ErrConnectionCapacity を返す", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{MaxConnections: 1})
			_, err := reg.register(testRequest)
			require.NoError(t, err)

			_, err = reg.register(testRequest)

			require.ErrorIs(t, err, ErrConnectionCapacity)
		})
	})
}

func TestRegistry_unregister(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("索引から外して容量を返し終わりを知らせる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn, err := reg.register(testRequest)
			require.NoError(t, err)

			reg.unregister(context.Background(), conn)

			<-conn.done
			assert.Empty(t, reg.conns)
			assert.Empty(t, reg.byStream, "空になった区画ごと消えること")
			assert.Empty(t, reg.bySubject)
		})

		t.Run("stream と閉じた理由だけを Info に出す", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			log, logs := logging.NewObservedTestLogger(t)
			reg.logging = log
			conn, err := reg.register(testRequest)
			require.NoError(t, err)
			conn.close(closeReasonRevoked)

			reg.unregister(context.Background(), conn)

			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			assert.Equal(t, "info", entry.Level.String())
			assert.Equal(t, map[string]any{
				logging.StreamIDKey:    "stream-1",
				logging.CloseReasonKey: "revoked",
			}, entry.ContextMap())
		})

		t.Run("既に閉じている接続の理由は上書きしない", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn, err := reg.register(testRequest)
			require.NoError(t, err)
			conn.close(closeReasonRevoked)

			reg.unregister(context.Background(), conn)

			assert.Equal(t, closeReasonRevoked, conn.reason)
		})
	})
}

func TestRegistry_admit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("枠が空いていれば確保する", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})

			require.NoError(t, reg.admit(context.Background(), testConn()))
			assert.False(t, reg.sem.TryAcquire(1), "枠を確保したまま返ること")
		})

		t.Run("待っている間に枠が空けば確保する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
				require.True(t, reg.sem.TryAcquire(1))
				time.AfterFunc(admissionWait/2, func() { reg.sem.Release(1) })

				require.NoError(t, reg.admit(context.Background(), testConn()))
				assert.False(t, reg.sem.TryAcquire(1), "枠を確保したまま返ること")
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待っても空かなければ ErrReplayAdmission を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
				require.True(t, reg.sem.TryAcquire(1))

				conn := testConn()

				require.ErrorIs(t, reg.admit(context.Background(), conn), ErrReplayAdmission)
				assert.Equal(t, rejectReasonAdmission, requireClosed(t, conn))
			})
		})

		t.Run("要求の期限が先に来たら ErrCanceled を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
				require.True(t, reg.sem.TryAcquire(1))
				ctx, cancel := context.WithTimeout(context.Background(), admissionWait/2)
				defer cancel()

				conn := testConn()

				require.ErrorIs(t, reg.admit(ctx, conn), apperror.ErrCanceled)
				assert.Equal(t, closeReasonCanceled, requireClosed(t, conn))
			})
		})

		t.Run("要求が既に終わっていれば、枠が空いていても確保せず ErrCanceled を返す", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(xerrors.New("独自の理由"))

			require.ErrorIs(t, reg.admit(ctx, testConn()), apperror.ErrCanceled)
			assertOneFreeSlot(t, reg)
		})

		t.Run("失効が先なら、枠を待てずに要求も終わっていても失効として断る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			ctx, cancel := context.WithCancel(context.Background())
			conn := testConn()
			conn.close(closeReasonRevoked)
			cancel()

			require.ErrorIs(t, reg.admit(ctx, conn), ucrealtime.ErrTicketInvalid)
			assert.Equal(t, closeReasonRevoked, requireClosed(t, conn))
			assertOneFreeSlot(t, reg)
		})

		t.Run("接続が既に閉じていれば、枠が空いていても確保したままにしない", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			conn := testConn()
			conn.close(closeReasonDraining)

			require.ErrorIs(t, reg.admit(context.Background(), conn), ErrDraining)
			assertOneFreeSlot(t, reg)
		})
	})
}

func TestRegistry_confirmSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が開いていれば枠を持ったままにする", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			require.True(t, reg.sem.TryAcquire(1))

			require.NoError(t, reg.confirmSlot(context.Background(), testConn()))
			assert.False(t, reg.sem.TryAcquire(1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が閉じていれば枠を返して断る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			require.True(t, reg.sem.TryAcquire(1))
			conn := testConn()
			conn.close(closeReasonRevoked)

			require.ErrorIs(t, reg.confirmSlot(context.Background(), conn), ucrealtime.ErrTicketInvalid)
			assertOneFreeSlot(t, reg)
		})

		t.Run("要求が終わっていれば、接続を閉じて枠を返す", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			require.True(t, reg.sem.TryAcquire(1))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			conn := testConn()

			require.ErrorIs(t, reg.confirmSlot(ctx, conn), apperror.ErrCanceled)
			assert.Equal(t, closeReasonCanceled, requireClosed(t, conn))
			assertOneFreeSlot(t, reg)
		})

		t.Run("失効が先なら、要求も終わっていても失効として断る", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
			require.True(t, reg.sem.TryAcquire(1))
			ctx, cancel := context.WithCancel(context.Background())
			conn := testConn()
			conn.close(closeReasonRevoked)
			cancel()

			require.ErrorIs(t, reg.confirmSlot(ctx, conn), ucrealtime.ErrTicketInvalid)
			assertOneFreeSlot(t, reg)
		})
	})
}

func TestRegistry_refuseAdmission(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間切れなら、枠を待ち切れなかった拒否として数える", func(t *testing.T) {
			t.Parallel()

			reg, rec := recordedRegistry(t)
			c := testEchoContext(context.Background(), httptest.NewRecorder())

			reg.refuseAdmission(context.Background(), c, ErrReplayAdmission)

			assert.Equal(t, []string{"{} value=1"}, metricPoints(t, rec, "realtime.replay.admission_timeouts"))
			assert.Equal(t, []string{`{reason=STRING:"admission"} value=1`}, metricPoints(t, rec, "realtime.connections.rejected"))
			assert.Equal(t, "5", c.Response().Header().Get("Retry-After"))
		})

		t.Run("要求の終わりなら、計測も Retry-After も付けない", func(t *testing.T) {
			t.Parallel()

			reg, rec := recordedRegistry(t)
			c := testEchoContext(context.Background(), httptest.NewRecorder())

			reg.refuseAdmission(context.Background(), c, apperror.ErrCanceled)

			assert.Empty(t, metricPoints(t, rec, "realtime.replay.admission_timeouts"))
			assert.Empty(t, metricPoints(t, rec, "realtime.connections.rejected"))
			assert.Empty(t, c.Response().Header().Get("Retry-After"))
		})
	})
}

func Test_waitEndReason(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間切れが先なら、その後に要求が終わっても枠不足になる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				waitCtx, stop := context.WithTimeoutCause(ctx, admissionWait, errAdmissionWaitElapsed)
				defer stop()
				<-waitCtx.Done()
				cancel()

				assert.Equal(t, rejectReasonAdmission, waitEndReason(waitCtx))
			})
		})

		t.Run("要求の終わりなら、独自の原因が ErrReplayAdmission でも取り消しになる", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(ErrReplayAdmission)

			assert.Equal(t, closeReasonCanceled, waitEndReason(ctx))
		})
	})
}

func Test_closedBeforeCommit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("枠待ちの時間切れで閉じた接続は ErrReplayAdmission になる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(rejectReasonAdmission)

			require.ErrorIs(t, closedBeforeCommit(conn), ErrReplayAdmission)
		})

		t.Run("停止で閉じた接続は ErrDraining になる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonDraining)

			require.ErrorIs(t, closedBeforeCommit(conn), ErrDraining)
		})

		t.Run("失効で閉じた接続は ErrTicketInvalid になる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonRevoked)

			require.ErrorIs(t, closedBeforeCommit(conn), ucrealtime.ErrTicketInvalid)
		})

		t.Run("それ以外で閉じた接続は ErrCanceled になる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonCanceled)

			require.ErrorIs(t, closedBeforeCommit(conn), apperror.ErrCanceled)
		})
	})
}

func TestRegistry_startDraining(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受付を止めてそのとき保持していた接続を返す", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn, err := reg.register(testRequest)
			require.NoError(t, err)

			got := reg.startDraining()

			require.Len(t, got, 1)
			assert.Equal(t, conn, got[0])
			assert.True(t, reg.draining)
		})
	})
}

func Test_values(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区画の接続を slice にする", func(t *testing.T) {
			t.Parallel()

			conn := testConn()

			got := values(map[uint64]*connection{conn.id: conn})

			require.Len(t, got, 1)
			assert.Equal(t, conn, got[0])
		})

		t.Run("空の区画は空の slice になる", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, values(nil))
		})
	})
}

func Test_addIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区画が無ければ作って加える", func(t *testing.T) {
			t.Parallel()

			m := map[rt.StreamID]map[uint64]*connection{}
			conn := testConn()

			addIndex(m, "stream-1", conn)

			assert.Equal(t, conn, m["stream-1"][conn.id])
		})
	})
}

func Test_removeIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後の 1 本を外すと区画ごと消える", func(t *testing.T) {
			t.Parallel()

			m := map[rt.StreamID]map[uint64]*connection{}
			conn := testConn()
			addIndex(m, "stream-1", conn)

			removeIndex(m, "stream-1", conn.id)

			assert.Empty(t, m, "stream の数に限りが無いので区画を残さないこと")
		})

		t.Run("知らない key を外しても壊れない", func(t *testing.T) {
			t.Parallel()

			m := map[rt.StreamID]map[uint64]*connection{}

			assert.NotPanics(t, func() { removeIndex(m, "stream-unknown", 1) })
		})
	})
}

func Test_rejectionReason(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止中は draining として断る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, closeReasonDraining, rejectionReason(ErrDraining))
		})

		t.Run("fan-out の不調は degraded として断る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, rejectReasonDegraded, rejectionReason(ErrDegraded))
		})

		t.Run("枠待ち切れは admission として断る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, rejectReasonAdmission, rejectionReason(ErrReplayAdmission))
		})

		t.Run("上限到達とそれ以外は capacity に落ちる", func(t *testing.T) {
			t.Parallel()

			// 既定を capacity にしているので、分類し忘れた拒否は容量として現れます。
			// 新しい拒否理由を足したらここへ 1 行増やすこと。
			assert.Equal(t, rejectReasonCapacity, rejectionReason(ErrConnectionCapacity))
			assert.Equal(t, rejectReasonCapacity, rejectionReason(xerrors.New("unclassified")))
		})
	})
}

func TestRegistry_deliver(t *testing.T) {
	t.Parallel()

	const originTrace = "4bf92f3577b34da6a3ce929d0e0e4736"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出せたら継続し、起点 trace への link を持つ span と、発生からの時間を残す", func(t *testing.T) {
			t.Parallel()

			tf, recorded := observability.NewRecordingTracerFactory(t)
			rec := testkit.NewMetricRecorder(t)
			reg := NewRegistry(
				mock_ucrealtime.NewMockReplayer(gomock.NewController(t)), newFakeSleeper(),
				logging.NewTestLogger(t), tf,
				recordedMetrics(t, rec), &fakeFanoutHealth{}, Settings{},
			)
			conn := testConn()
			e := testEvent(1)
			e.Origin = map[string]string{"traceparent": "00-" + originTrace + "-00f067aa0ba902b7-01"}

			var got bool
			// ResponseRecorder は SetWriteDeadline を持たず書き込み前に失敗するため、実サーバーで走らせます。
			_, err := captureSSE(t, func(w *sseWriter) error {
				require.NoError(t, w.commit())
				got = reg.deliver(context.Background(), conn, w, e)

				return nil
			})
			require.NoError(t, err)
			assert.True(t, got)

			spans := recorded()
			require.Len(t, spans, 1)
			require.Len(t, spans[0].Links(), 1, "起点 command の trace へ link を張ること")
			assert.Equal(t, originTrace, spans[0].Links()[0].SpanContext.TraceID().String())
			assert.Len(t, metricPoints(t, rec, "realtime.delivery.latency_ms"), 1)
		})

		t.Run("起点 trace を持たない event は link 無しで配る", func(t *testing.T) {
			t.Parallel()

			tf, recorded := observability.NewRecordingTracerFactory(t)
			reg := NewRegistry(
				mock_ucrealtime.NewMockReplayer(gomock.NewController(t)), newFakeSleeper(),
				logging.NewTestLogger(t), tf,
				otelmetrics.NewNoopRealtimeMetrics(t), &fakeFanoutHealth{}, Settings{},
			)

			_, err := captureSSE(t, func(w *sseWriter) error {
				require.NoError(t, w.commit())
				assert.True(t, reg.deliver(context.Background(), testConn(), w, testEvent(1)))

				return nil
			})
			require.NoError(t, err)

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Empty(t, spans[0].Links(), "伝搬が途切れた event は link 無しで済ませること")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出せなければ接続を閉じて継続しない", func(t *testing.T) {
			t.Parallel()

			reg, rec := recordedRegistry(t)
			conn := testConn()

			// ResponseRecorder は SetWriteDeadline を持たないので、書き込みが必ず失敗します。
			assert.False(t, reg.deliver(
				context.Background(), conn, newSSEWriter(httptest.NewRecorder(), writeDeadline), testEvent(1),
			))
			assert.NotEmpty(t, conn.reason)
			assert.Empty(t, metricPoints(t, rec, "realtime.delivery.latency_ms"), "届かなかった event の時間は残さないこと")
		})
	})
}

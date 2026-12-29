package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	bw "go-boilerplate/internal/usecase/boundary/worker"
	mock_worker "go-boilerplate/internal/usecase/boundary/worker/mock"
	"go-boilerplate/internal/usecase/boundary/worker/testkit"
	"go-boilerplate/pkg/xerrors"
)

// newTestEngine は、noop な tracer/metrics/logger を注入した Engine を生成します。
func newTestEngine(t *testing.T, set Settings, w bw.Worker) *Engine {
	t.Helper()
	eng, err := New(
		[]bw.Worker{w},
		set,
		observability.NewNoopTracerFactory(t),
		otelmetrics.NewNoopWorkerMetrics(t),
		logging.NewTestLogger(t),
	)
	require.NoError(t, err)
	return eng
}

// resumeAndWait は、release を待つ処理を再開させ、終わるまで待ちます。synctest の中で呼びます。
// 待たずにテストを終えると、残った処理のログの出力が、テストの終了と競合します。
func resumeAndWait(release chan struct{}) {
	close(release)
	synctest.Wait()
}

func TestEngine_Names(t *testing.T) {
	t.Parallel()

	noop := handlerFunc(func(context.Context, bw.Message) error { return nil })

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録された worker 名がソート順で返る", func(t *testing.T) {
			t.Parallel()

			w1 := testWorker{name: "c", cons: testkit.NewFake(), handler: noop}
			w2 := testWorker{name: "a", cons: testkit.NewFake(), handler: noop}
			w3 := testWorker{name: "b", cons: testkit.NewFake(), handler: noop}
			eng, err := New(
				[]bw.Worker{w1, w2, w3},
				baseSettings(),
				observability.NewNoopTracerFactory(t),
				otelmetrics.NewNoopWorkerMetrics(t),
				logging.NewTestLogger(t),
			)
			require.NoError(t, err)

			assert.Equal(t, []string{"a", "b", "c"}, eng.Names())
		})

		t.Run("worker が 0 件の場合は空スライスを返す", func(t *testing.T) {
			t.Parallel()

			eng, err := New(
				nil,
				baseSettings(),
				observability.NewNoopTracerFactory(t),
				otelmetrics.NewNoopWorkerMetrics(t),
				logging.NewTestLogger(t),
			)
			require.NoError(t, err)

			assert.Empty(t, eng.Names())
		})
	})
}

func TestEngine_Healthy(t *testing.T) {
	t.Parallel()

	noop := handlerFunc(func(context.Context, bw.Message) error { return nil })

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Run 実行中で進捗が新鮮な場合は true", func(t *testing.T) {
			t.Parallel()

			w := testWorker{name: "w", cons: testkit.NewFake(), handler: noop}
			eng := newTestEngine(t, baseSettings(), w)
			eng.active.Store(true)
			eng.markProgress()

			assert.True(t, eng.Healthy())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Run 未実行の場合は false", func(t *testing.T) {
			t.Parallel()

			w := testWorker{name: "w", cons: testkit.NewFake(), handler: noop}
			eng := newTestEngine(t, baseSettings(), w)

			assert.False(t, eng.Healthy())
		})

		t.Run("Run 実行中でも進捗が古い場合は false", func(t *testing.T) {
			t.Parallel()

			w := testWorker{name: "w", cons: testkit.NewFake(), handler: noop}
			set := baseSettings()
			set.ProgressStaleAfter = 10 * time.Millisecond
			eng := newTestEngine(t, set, w)
			eng.active.Store(true)
			eng.progress.Store(time.Now().Add(-time.Second).UnixNano())

			assert.False(t, eng.Healthy())
		})
	})
}

func TestSettings_normalize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ゼロ値の場合は全項目が既定値で補完される", func(t *testing.T) {
			t.Parallel()

			s := Settings{}
			s.normalize()

			assert.Equal(t, 1, s.Concurrency)
			assert.Equal(t, 1, s.MaxInFlight)
			assert.Equal(t, 1, s.BatchSize)
			assert.Equal(t, defaultDrainTimeout, s.DrainTimeout)
			assert.Equal(t, 1, s.CircuitHalfOpenProbe)
			assert.Equal(t, defaultProgressStaleAfter, s.ProgressStaleAfter)
			assert.Equal(t, defaultNackBackoffInitial, s.NackBackoffInitial)
			assert.Equal(t, defaultNackBackoffMax, s.NackBackoffMax)
			assert.Equal(t, defaultCircuitOpenBackoffInitial, s.CircuitOpenBackoffInitial)
			assert.Equal(t, defaultCircuitOpenBackoffMax, s.CircuitOpenBackoffMax)
			assert.Equal(t, defaultReceiveBackoffInitial, s.ReceiveBackoffInitial)
			assert.Equal(t, defaultReceiveBackoffMax, s.ReceiveBackoffMax)
		})

		t.Run("MaxInFlight が Concurrency 未満の場合は Concurrency まで引き上げる", func(t *testing.T) {
			t.Parallel()

			s := Settings{Concurrency: 5, MaxInFlight: 2, BatchSize: 1}
			s.normalize()

			assert.Equal(t, 5, s.MaxInFlight)
		})

		t.Run("BatchSize が MaxInFlight を超える場合は MaxInFlight まで切り詰める", func(t *testing.T) {
			t.Parallel()

			s := Settings{Concurrency: 2, MaxInFlight: 4, BatchSize: 10}
			s.normalize()

			assert.Equal(t, 4, s.BatchSize)
		})

		t.Run("BatchSize が 1 未満の場合は 1 に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{Concurrency: 2, MaxInFlight: 4, BatchSize: 0}
			s.normalize()

			assert.Equal(t, 1, s.BatchSize)
		})

		t.Run("CircuitHalfOpenProbe が 1 未満の場合は 1 に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{CircuitHalfOpenProbe: 0}
			s.normalize()

			assert.Equal(t, 1, s.CircuitHalfOpenProbe)
		})

		t.Run("ProgressStaleAfter が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{ProgressStaleAfter: -1}
			s.normalize()

			assert.Equal(t, defaultProgressStaleAfter, s.ProgressStaleAfter)
		})

		t.Run("NackBackoffInitial が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{NackBackoffInitial: -1}
			s.normalize()

			assert.Equal(t, defaultNackBackoffInitial, s.NackBackoffInitial)
		})

		t.Run("NackBackoffMax が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{NackBackoffMax: -1}
			s.normalize()

			assert.Equal(t, defaultNackBackoffMax, s.NackBackoffMax)
		})

		t.Run("CircuitOpenBackoffInitial が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{CircuitOpenBackoffInitial: -1}
			s.normalize()

			assert.Equal(t, defaultCircuitOpenBackoffInitial, s.CircuitOpenBackoffInitial)
		})

		t.Run("CircuitOpenBackoffMax が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{CircuitOpenBackoffMax: -1}
			s.normalize()

			assert.Equal(t, defaultCircuitOpenBackoffMax, s.CircuitOpenBackoffMax)
		})

		t.Run("ReceiveBackoffInitial が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{ReceiveBackoffInitial: -1}
			s.normalize()

			assert.Equal(t, defaultReceiveBackoffInitial, s.ReceiveBackoffInitial)
		})

		t.Run("ReceiveBackoffMax が 0 以下の場合は既定値に補完する", func(t *testing.T) {
			t.Parallel()

			s := Settings{ReceiveBackoffMax: -1}
			s.normalize()

			assert.Equal(t, defaultReceiveBackoffMax, s.ReceiveBackoffMax)
		})

		t.Run("有効な値が指定されている場合はそのまま保持する", func(t *testing.T) {
			t.Parallel()

			s := Settings{
				Concurrency:           3,
				MaxInFlight:           10,
				BatchSize:             5,
				DrainTimeout:          10 * time.Second,
				CircuitHalfOpenProbe:  3,
				ProgressStaleAfter:    5 * time.Second,
				NackBackoffInitial:    2 * time.Second,
				NackBackoffMax:        10 * time.Second,
				ReceiveBackoffInitial: 20 * time.Millisecond,
				ReceiveBackoffMax:     40 * time.Millisecond,
			}
			s.normalize()

			assert.Equal(t, 3, s.Concurrency)
			assert.Equal(t, 10, s.MaxInFlight)
			assert.Equal(t, 5, s.BatchSize)
			assert.Equal(t, 10*time.Second, s.DrainTimeout)
			assert.Equal(t, 3, s.CircuitHalfOpenProbe)
			assert.Equal(t, 5*time.Second, s.ProgressStaleAfter)
			assert.Equal(t, 2*time.Second, s.NackBackoffInitial)
			assert.Equal(t, 10*time.Second, s.NackBackoffMax)
			assert.Equal(t, 20*time.Millisecond, s.ReceiveBackoffInitial)
			assert.Equal(t, 40*time.Millisecond, s.ReceiveBackoffMax)
		})
	})
}

func TestNewState(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成直後の Snapshot はゼロ値を返す", func(t *testing.T) {
			t.Parallel()

			s := NewState()
			require.NotNil(t, s)

			name, done := s.Snapshot()
			assert.Empty(t, name)
			assert.Nil(t, done)
		})
	})
}

func Test_state_Set(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定した worker 名と done が Snapshot で取得できる", func(t *testing.T) {
			t.Parallel()

			s := NewState()
			done := make(chan error, 1)
			s.Set("w", done)

			name, gotDone := s.Snapshot()
			assert.Equal(t, "w", name)
			assert.Equal(t, done, gotDone)
		})
	})
}

func Test_state_Snapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Set 前はゼロ値、Set 後は設定値を返す", func(t *testing.T) {
			t.Parallel()

			s := NewState()
			name, done := s.Snapshot()
			assert.Empty(t, name)
			assert.Nil(t, done)

			ch := make(chan error, 1)
			s.Set("worker", ch)

			name, done = s.Snapshot()
			assert.Equal(t, "worker", name)
			assert.Equal(t, ch, done)
		})
	})
}

func Test_classify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ErrFatal をラップした error は catFatal に分類する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, catFatal, classify(xerrors.Wrap(apperror.ErrFatal, "config broken")))
		})

		t.Run("ErrPermanent をラップした error は catPermanent に分類する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, catPermanent, classify(xerrors.Wrap(apperror.ErrPermanent, "bad message")))
		})

		t.Run("ErrRetryable をラップした error は catRetryable に分類する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, catRetryable, classify(xerrors.Wrap(apperror.ErrRetryable, "downstream")))
		})

		t.Run("いずれのセンチネルにも該当しない error は catRetryable に分類する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, catRetryable, classify(xerrors.New("unclassified")))
		})
	})
}

func Test_run_routePermanent(t *testing.T) {
	t.Parallel()

	cause := xerrors.Wrap(apperror.ErrPermanent, "bad message")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("FailureHandler への退避に成功してから Ack する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			consumer := mock_worker.NewMockConsumer(ctrl)
			failure := mock_worker.NewMockFailureHandler(ctrl)
			message := bw.Message{ID: "a"}
			gomock.InOrder(
				failure.EXPECT().Fail(gomock.Any(), message, cause).Return(nil),
				consumer.EXPECT().Ack(gomock.Any(), message).Return(nil),
			)
			w := testWorker{name: "w", cons: consumer, failure: failure}
			r := newRun(newTestEngine(t, baseSettings(), w), w)

			require.NoError(t, r.routePermanent(context.Background(), delivery{msg: message, stopExtend: noExtend}, cause))
		})

		t.Run("退避のログを書き終えてから、Ack する", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				consumer, failure := mock_worker.NewMockConsumer(ctrl), mock_worker.NewMockFailureHandler(ctrl)
				failure.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				began := time.Now()
				var ackedAfter time.Duration
				consumer.EXPECT().Ack(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, bw.Message) error {
					ackedAfter = time.Since(began)
					return nil
				})
				logger := mock_logging.NewMockLogger(ctrl)
				logger.EXPECT().Named("worker.process").Return(logger)
				logger.EXPECT().Warn(gomock.Any(), gomock.Any(), gomock.Any()).Do(
					func(context.Context, string, ...*logging.Field) { time.Sleep(time.Minute) },
				)
				w := testWorker{name: "w", cons: consumer, failure: failure}
				r := newRun(newTestEngine(t, baseSettings(), w), w)
				r.e.log = logger

				require.NoError(t, r.routePermanent(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, cause))

				assert.Equal(t, time.Minute, ackedAfter)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("FailureHandler が失敗した場合は Ack せずその error を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			fh := mock_worker.NewMockFailureHandler(ctrl)
			boom := xerrors.New("failure boom")
			fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).Return(boom)

			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, failure: fh, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, baseSettings(), w), w)

			err := r.routePermanent(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, cause)

			require.ErrorIs(t, err, boom)
			assert.Empty(t, f.AckedIDs())
		})
	})
}

func Test_run_onPollError(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Receive 失敗をエラーログに残しサーキットへ失敗を計上する", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			eng, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)
			r := newRun(eng, w)

			r.onPollError(context.Background(), xerrors.New("broker unreachable"))

			assert.Equal(t, 1, observed.FilterMessage("receive error").Len())
			assert.Equal(t, phaseOpen, r.cb.phaseNow())
		})
	})
}

func Test_run_dispatchAll(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信メッセージが 0 件の場合は何も dispatch せず返る", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, baseSettings(), w), w)

			r.dispatchAll(context.Background(), nil, nil)

			assert.Empty(t, r.inflight)
		})

		t.Run("受信した全件に、その受信の試行を付けて渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				w := testWorker{name: "w", cons: testkit.NewFake(), handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
				r := newRun(newTestEngine(t, baseSettings(), w), w)
				got := make(chan delivery, 2)
				r.keyed = newKeyedDispatcher(2, func(_ context.Context, d delivery) { got <- d })
				probe := &probeBatch{}

				r.dispatchAll(context.Background(), []bw.Message{{ID: "a"}, {ID: "b"}}, probe)
				synctest.Wait()

				require.Len(t, got, 2)
				first, second := <-got, <-got
				assert.ElementsMatch(t, []string{"a", "b"}, []string{first.msg.ID, second.msg.ID})
				assert.Same(t, probe, first.probe)
				assert.Same(t, probe, second.probe)
				first.stopExtend()
				second.stopExtend()
			})
		})
	})
}

func Test_run_waitForSlot(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		return newRun(newTestEngine(t, baseSettings(), w), w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("in-flight に空きがある場合は即座に空き数を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)

			free, ok := r.waitForSlot(context.Background())

			assert.True(t, ok)
			assert.Equal(t, cap(r.inflight), free)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("in-flight が満杯かつ ctx がキャンセル済みの場合は中断する", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			for range cap(r.inflight) {
				r.inflight <- struct{}{}
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			free, ok := r.waitForSlot(ctx)

			assert.False(t, ok)
			assert.Zero(t, free)
		})
	})
}

func Test_msgFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker 名・message id・receive count を正しいキーと値で返す（trace_id は Logger が注入する）", func(t *testing.T) {
			t.Parallel()

			fields := msgFields("w", bw.Message{ID: "a", ReceiveCount: 2})

			require.Len(t, fields, 3)
			assert.Equal(t, logging.String(logging.WorkerNameKey, "w"), fields[0])
			assert.Equal(t, logging.String(logging.MessageIDKey, "a"), fields[1])
			assert.Equal(t, logging.Int(logging.ReceiveCountKey, 2), fields[2])
		})
	})
}

func Test_keyedDispatcher_dispatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PartitionKey が空の場合はそのまま proc を起動する", func(t *testing.T) {
			t.Parallel()

			got := make(chan string, 1)
			kd := newKeyedDispatcher(1, func(_ context.Context, d delivery) {
				got <- d.msg.ID
			})

			kd.dispatch(context.Background(), delivery{msg: bw.Message{ID: "a"}})

			select {
			case id := <-got:
				assert.Equal(t, "a", id)
			case <-time.After(time.Second):
				t.Fatal("proc が起動されなかった")
			}
		})

		t.Run("PartitionKey が非空の場合は key ごとの runner 経由で proc を実行する", func(t *testing.T) {
			t.Parallel()

			got := make(chan string, 1)
			kd := newKeyedDispatcher(1, func(_ context.Context, d delivery) {
				got <- d.msg.ID
			})

			kd.dispatch(context.Background(), delivery{msg: bw.Message{ID: "a", PartitionKey: "k"}})

			select {
			case id := <-got:
				assert.Equal(t, "a", id)
			case <-time.After(time.Second):
				t.Fatal("proc が起動されなかった")
			}
		})
	})
}

func Test_keyedDispatcher_runKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同一 key のメッセージを投入順に直列処理する", func(t *testing.T) {
			t.Parallel()

			var mu sync.Mutex
			var order []string
			overlapped := false
			running := 0

			done := make(chan struct{}, 3)
			kd := newKeyedDispatcher(3, func(_ context.Context, d delivery) {
				mu.Lock()
				running++
				overlapped = overlapped || running > 1
				order = append(order, d.msg.ID)
				mu.Unlock()

				time.Sleep(tick) // 直列でなければ処理が重なるだけの幅を作る

				mu.Lock()
				running--
				mu.Unlock()
				done <- struct{}{}
			})

			kd.dispatch(context.Background(), delivery{msg: bw.Message{ID: "a", PartitionKey: "k"}})
			kd.dispatch(context.Background(), delivery{msg: bw.Message{ID: "b", PartitionKey: "k"}})
			kd.dispatch(context.Background(), delivery{msg: bw.Message{ID: "c", PartitionKey: "k"}})

			for range 3 {
				select {
				case <-done:
				case <-time.After(eventually):
					t.Fatal("同一 key のメッセージが処理されなかった")
				}
			}

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []string{"a", "b", "c"}, order)
			assert.False(t, overlapped)
		})

		t.Run("滞留が無くなった key の runner は破棄される", func(t *testing.T) {
			t.Parallel()

			processed := make(chan struct{}, 1)
			kd := newKeyedDispatcher(1, func(context.Context, delivery) { processed <- struct{}{} })

			kd.dispatch(context.Background(), delivery{msg: bw.Message{ID: "a", PartitionKey: "k"}})

			select {
			case <-processed:
			case <-time.After(eventually):
				t.Fatal("メッセージが処理されなかった")
			}
			require.Eventually(t, func() bool {
				kd.mu.Lock()
				defer kd.mu.Unlock()
				return len(kd.runners) == 0
			}, eventually, tick)
		})
	})
}

func Test_run_waitCooldown(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		set := baseSettings()
		set.CircuitFailureThreshold = 1
		set.CircuitOpenBackoffInitial = 10 * time.Millisecond
		return newRun(newTestEngine(t, set, w), w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cooldown 経過後に Half-open へ遷移して true を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			r.cb.onFailure(nil)
			require.Equal(t, phaseOpen, r.cb.phaseNow())

			ok := r.waitCooldown(context.Background())

			assert.True(t, ok)
			assert.Equal(t, phaseHalfOpen, r.cb.phaseNow())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機中に ctx がキャンセルされると false を返し遷移しない", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			r.cb.onFailure(nil)
			require.Equal(t, phaseOpen, r.cb.phaseNow())
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			ok := r.waitCooldown(ctx)

			assert.False(t, ok)
			assert.Equal(t, phaseOpen, r.cb.phaseNow())
		})
	})
}

func Test_run_acquire(t *testing.T) {
	t.Parallel()

	type acquired struct {
		n     int
		probe *probeBatch
		ok    bool
	}

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		set := baseSettings()
		set.MaxInFlight = 10
		set.BatchSize = 10
		set.CircuitHalfOpenProbe = 2
		set.CircuitFailureThreshold = 1
		return newRun(newTestEngine(t, set, w), w)
	}

	// probing は、2 件が届いて処理中の試行と、その結果を待つ acquire を用意します。
	probing := func(ctx context.Context, t *testing.T, r *run) (*probeBatch, <-chan acquired) {
		t.Helper()
		r.cb.onFailure(nil)
		r.cb.toHalfOpen()
		n, probe, ok := r.acquire(ctx)
		require.True(t, ok)
		require.NotNil(t, probe)
		require.Equal(t, 2, n)
		r.cb.probeReceived(probe, 2)
		for range 2 {
			r.inflight <- struct{}{}
			r.wg.Add(1)
		}

		got := make(chan acquired, 1)
		go func() {
			n, probe, ok := r.acquire(ctx)
			got <- acquired{n, probe, ok}
		}()
		synctest.Wait()
		require.Empty(t, got)
		return probe, got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Closed では BatchSize までを、試行ではない受信として許可する", func(t *testing.T) {
			t.Parallel()

			n, probe, ok := newTestRun(t).acquire(context.Background())

			assert.True(t, ok)
			assert.Nil(t, probe)
			assert.Equal(t, 10, n)
		})

		t.Run("Closed では、in-flight の空きが BatchSize より少なければ空き数までにする", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			r.inflight <- struct{}{}

			n, probe, ok := r.acquire(context.Background())

			assert.True(t, ok)
			assert.Nil(t, probe)
			assert.Equal(t, 9, n)
		})

		t.Run("Half-open でも、in-flight の空きが試行の上限より少なければ空き数までにする", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			for range 9 {
				r.inflight <- struct{}{}
			}
			r.cb.onFailure(nil)
			r.cb.toHalfOpen()

			n, probe, ok := r.acquire(context.Background())

			assert.True(t, ok)
			assert.NotNil(t, probe)
			assert.Equal(t, 1, n)
		})

		t.Run("Half-open では試行の全件が成功するまで次の受信を許可しない", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				r := newTestRun(t)
				probe, got := probing(ctx, t, r)

				r.cb.onSuccess(probe)
				r.finishMessage(ctx)
				synctest.Wait()
				require.Empty(t, got)

				r.cb.onSuccess(probe)
				r.finishMessage(ctx)
				assert.Equal(t, acquired{n: 10, ok: true}, <-got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctx が完了している場合は Receive せず false を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			n, probe, ok := newTestRun(t).acquire(ctx)

			assert.False(t, ok)
			assert.Nil(t, probe)
			assert.Zero(t, n)
		})

		t.Run("試行の結果を待つ間に ctx がキャンセルされると false を返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, got := probing(ctx, t, newTestRun(t))

				cancel()

				assert.Equal(t, acquired{}, <-got)
			})
		})
	})
}

func Test_run_warnIfPoison(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T, threshold int) (*run, func() int) {
		t.Helper()
		logger, observed := logging.NewObservedTestLogger(t)
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		set := baseSettings()
		set.ReceiveCountWarnThreshold = threshold
		eng, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
		require.NoError(t, err)
		return newRun(eng, w), func() int { return observed.FilterMessage("receive count threshold reached").Len() }
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ReceiveCount が閾値以上の場合は warn ログを出す", func(t *testing.T) {
			t.Parallel()

			r, warnCount := newTestRun(t, 3)

			r.warnIfPoison(context.Background(), bw.Message{ID: "a", ReceiveCount: 3})

			assert.Equal(t, 1, warnCount())
		})

		t.Run("ReceiveCount が閾値未満の場合は warn しない", func(t *testing.T) {
			t.Parallel()

			r, warnCount := newTestRun(t, 3)

			r.warnIfPoison(context.Background(), bw.Message{ID: "a", ReceiveCount: 2})

			assert.Zero(t, warnCount())
		})

		t.Run("閾値が 0 以下の場合は warn しない", func(t *testing.T) {
			t.Parallel()

			r, warnCount := newTestRun(t, 0)

			r.warnIfPoison(context.Background(), bw.Message{ID: "a", ReceiveCount: 100})

			assert.Zero(t, warnCount())
		})
	})
}

func Test_run_triggerFatal(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		r := newRun(newTestEngine(t, baseSettings(), w), w)
		r.cancel = func() {} // loop 未起動でも triggerFatal が cancel を呼べるようにする
		return r
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初回の Fatal を記録する", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			boom := xerrors.New("boom")

			r.triggerFatal(boom)

			require.ErrorIs(t, r.fatalErr(), boom)
		})

		t.Run("既に Fatal が記録済みの場合は上書きしない", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			first := xerrors.New("first")
			second := xerrors.New("second")

			r.triggerFatal(first)
			r.triggerFatal(second)

			require.ErrorIs(t, r.fatalErr(), first)
		})
	})
}

func Test_run_loop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("drainが打ち切られるまでにFatalが無ければnilを返し、未完了のメッセージはAckしていない", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer resumeAndWait(release)
				f := testkit.NewFake()
				f.Enqueue(bw.Message{ID: "a"})
				w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error {
					<-release
					return apperror.ErrFatal
				})}
				set := baseSettings()
				r := newRun(newTestEngine(t, set, w), w)
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan error, 1)
				go func() { done <- r.loop(ctx) }()
				synctest.Wait()
				cancel()
				stopped := time.Now()

				require.NoError(t, <-done)

				assert.Equal(t, set.DrainTimeout, time.Since(stopped))
				assert.Empty(t, f.AckedIDs())
			})
		})

		t.Run("処理のcontextは停止の合図の後も有効で、drainの期限でキャンセルされる", runLoopHandleContextLivesUntilDeadline)
		t.Run("drainの期限は、停止の合図ではなく、受信のループが戻った時から数える", runLoopCountsDeadlineFromIntakeEnd)
		t.Run("停止中に終わった処理の結果を、待たずに伝える", runLoopSettlesWhileDraining)
		t.Run("枠を待っていたメッセージは、停止すると始めずに差し戻す", runLoopReturnsMessageWaitingForSlot)
		t.Run("同じキーの先行を待っていたメッセージは、先行の確定の後に差し戻す", runLoopReturnsSameKeyAfterEarlierSettles)
		t.Run("同じキーの差し戻しは、先行の確定の応答が戻るまで送らない", runLoopReturnsSameKeyAfterEarlierResponds)
		t.Run("同じIDの再配送も、配送ごとに1回だけ確定する", runLoopSettlesEachDeliveryOnce)
		t.Run("期限の時点で通信中の確定は、キャンセルする", runLoopCancelsSettlingAtDeadline)
		t.Run("同じキーの先行が期限まで終わらなければ、後ろにも何も伝えない", runLoopLeavesSameKeyAfterDeadline)
		t.Run("未着手の差し戻しはReceiveが戻るのを待ち、停止と同時に届いた分も差し戻す", runLoopReturnsUnstartedAfterReceiveEnds)
		t.Run("枠を待つ間も延長し、確定した後は延長しない", runLoopExtendsWhileWaitingForSlot)
		t.Run("同じキーの先行を待つ間も延長する", runLoopExtendsWhileWaitingForSameKey)
		t.Run("退避している間も、Ackの直前まで延長する", runLoopExtendsWhileDeadLettering)
		t.Run("停止を待つ間も、確定か差し戻しの直前まで延長する", runLoopExtendsWhileDraining)
		t.Run("通信中のExtendが戻ってから、AckやNackを送る", runLoopSettlesAfterExtendReturns)
		t.Run("未着手の差し戻しも、通信中のExtendが戻ってから送る", runLoopReturnsUnstartedAfterExtendReturns)
		t.Run("AckやNackの通信中は延長しない", runLoopDoesNotExtendWhileSettling)
		t.Run("未着手を差し戻す通信中も延長しない", runLoopDoesNotExtendWhileReturningUnstarted)
		t.Run("ExtendIntervalが0なら、処理が長引いても延長しない", runLoopDoesNotExtendWhenIntervalNonPositive)
		t.Run("退避できたことは、通信中のExtendを待つ前に計上する", runLoopRecordsDeadLetterBeforeExtendReturns)
		t.Run("drainの期限の後に起きたFatalは、記録だけして何も伝えない", runLoopRecordsFatalAfterDeadline)
		t.Run("退避先の無いPermanentは、処理が終わったら延長を止める", runLoopStopsExtendingWithoutFailureHandler)
		t.Run("退避に失敗したメッセージは、延長を止める", runLoopStopsExtendingWhenDeadLetterFails)
		t.Run("FailureHandler の panic では確定させず、枠と延長を残さずに次のメッセージを処理する", runLoopSurvivesFailureHandlerPanic)
		t.Run("AckもNackもしない経路でも、通信中のExtendが戻るまでin-flightを空けない", runLoopHoldsInFlightUntilExtendReturns)
		t.Run("処理中も待機中も、drainの期限で延長を止める", runLoopStopsExtendingAtDeadline)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("drain中に起きた最初のFatalを、残りの処理を待ってから返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				first, second := xerrors.Wrap(apperror.ErrFatal, "first"), xerrors.Wrap(apperror.ErrFatal, "second")
				results := make(chan error, 2)
				h := handlerFunc(func(context.Context, bw.Message) error { return <-results })
				f := testkit.NewFake()
				f.Enqueue(bw.Message{ID: "a"}, bw.Message{ID: "b"})
				w := testWorker{name: "w", cons: f, handler: h}
				r := newRun(newTestEngine(t, baseSettings(), w), w)
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan error, 1)
				go func() { done <- r.loop(ctx) }()
				synctest.Wait()

				cancel()
				synctest.Wait() // 受信のループが抜け、drain が処理中の 2 件を待っている
				results <- first
				synctest.Wait()
				returnedEarly := len(done) > 0
				results <- second

				require.ErrorIs(t, <-done, first)
				assert.False(t, returnedEarly)
			})
		})

		t.Run("Fatalの後にdrainが打ち切られても、そのFatalを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer resumeAndWait(release)
				stuck := make(chan struct{})
				f := testkit.NewFake()
				f.Enqueue(bw.Message{ID: "fatal"}, bw.Message{ID: "stuck"})
				w := testWorker{name: "w", cons: f, handler: handlerFunc(func(_ context.Context, m bw.Message) error {
					if m.ID == "fatal" {
						<-stuck // もう 1 件が処理に入る前に停止すると、drain が待つ相手がいなくなる
						return apperror.ErrFatal
					}
					close(stuck)
					<-release
					return nil
				})}
				set := baseSettings()
				began := time.Now()

				require.ErrorIs(t, newRun(newTestEngine(t, set, w), w).loop(context.Background()), apperror.ErrFatal)

				assert.Equal(t, set.DrainTimeout, time.Since(began))
			})
		})

		t.Run("Fatalで止まるときも、ほかの処理は続けて結果を伝え、未着手は差し戻す", runLoopFatalLetsOthersFinish)
		t.Run("通信中のExtendが戻らなくても、Fatalで停止を始める", runLoopFatalStopsDespiteHungExtend)
	})
}

func Test_run_poll(t *testing.T) {
	t.Parallel()

	const ms = time.Millisecond
	type receiveStep struct {
		msgs []bw.Message
		err  error
	}
	fail := receiveStep{err: xerrors.New("broker unreachable")}
	message := receiveStep{msgs: []bw.Message{{ID: "a"}}}
	retryable := handlerFunc(func(context.Context, bw.Message) error { return apperror.ErrRetryable })

	// newPoll の Consumer は、steps を順に返し、尽きたら最後の step を返し続けます。2 つ目の返り値は、newPoll を呼んでから各 Receive までの経過時間です。
	newPoll := func(t *testing.T, set Settings, h bw.Handler, steps ...receiveStep) (*run, *[]time.Duration) {
		t.Helper()
		start := time.Now()
		var calls []time.Duration
		mc := mock_worker.NewMockConsumer(gomock.NewController(t))
		mc.EXPECT().Receive(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
			func(context.Context, int) ([]bw.Message, error) {
				calls = append(calls, time.Since(start))
				step := steps[min(len(calls), len(steps))-1]
				return step.msgs, step.err
			},
		)
		mc.EXPECT().NackWithBackoff(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
		w := testWorker{name: "w", cons: mc, handler: h}
		return newRun(newTestEngine(t, set, w), w), &calls
	}

	assertReceivedAt := func(t *testing.T, threshold int, runFor time.Duration, want []time.Duration, steps ...receiveStep) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			set := baseSettings()
			set.CircuitFailureThreshold = threshold
			set.CircuitOpenBackoffInitial = 10 * time.Second
			set.CircuitOpenBackoffMax = 10 * time.Second
			r, calls := newPoll(t, set, retryable, steps...)
			ctx, cancel := context.WithTimeout(context.Background(), runFor)
			defer cancel()

			r.poll(ctx, ctx)

			assert.Equal(t, want, *calls)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// Fake は空スライスを返せないため、このケースは生成 mock で Receive の 0 件を作る。
		t.Run("Half-openのprobeが0件でも再probeして成功メッセージをAckする", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				mc := mock_worker.NewMockConsumer(ctrl)

				var mu sync.Mutex
				step := 0
				mc.EXPECT().Receive(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
					func(ctx context.Context, _ int) ([]bw.Message, error) {
						mu.Lock()
						step++
						s := step
						mu.Unlock()
						switch s {
						case 1:
							return nil, xerrors.New("broker unreachable") // poll 失敗で circuit を Open へ trip
						case 2:
							return []bw.Message{}, nil // Half-open の probe が空振り
						case 3:
							return []bw.Message{{ID: "a"}}, nil // 再 probe で成功メッセージが届く
						default:
							<-ctx.Done() // 以降は intake を止め、ctx キャンセルで poll を終了させる
							return nil, ctx.Err()
						}
					},
				)

				acked := make(chan string, 1)
				mc.EXPECT().Ack(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
					func(_ context.Context, m bw.Message) error {
						select {
						case acked <- m.ID:
						default:
						}
						return nil
					},
				)

				set := baseSettings()
				set.Concurrency = 1
				set.MaxInFlight = 1
				set.BatchSize = 1
				set.CircuitHalfOpenProbe = 1
				set.CircuitFailureThreshold = 1
				set.CircuitOpenBackoffInitial = 10 * time.Millisecond
				set.CircuitOpenBackoffMax = 10 * time.Millisecond
				w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
				r := newRun(newTestEngine(t, set, w), w)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				pollDone := make(chan struct{})
				go func() {
					r.poll(ctx, ctx)
					close(pollDone)
				}()

				// 再 probe が行われなければ、bubble の全員が待ったままになり synctest が失敗させる。
				assert.Equal(t, "a", <-acked)

				cancel()
				<-pollDone
				r.wg.Wait()
			})
		})

		t.Run("Openの前に受信したものの成功では復旧せず、試行の全件の成功で通常の受信に戻る", runPollIgnoresOlderSuccess)
		t.Run("Openの前に受信したものの失敗では再遮断せず、試行の全件の成功で通常の受信に戻る", runPollIgnoresOlderFailure)
		t.Run("試行の1件が失敗すると残りを待たずにOpenへ戻り、cooldownの後に次の試行を受信する", runPollReopensOnProbeFailure)
		t.Run("試行の成功の後にもう1件が失敗してもOpenへ戻り、cooldownは1回分だけ伸びる", runPollReopensAfterProbeSuccess)
		t.Run("試行の失敗の後にもう1件が成功してもOpenのままで、cooldownは1回分だけ伸びる", runPollStaysOpenAfterProbeFailure)
		t.Run("終わった試行の遅れた失敗は、復旧の後も数えない", runPollIgnoresFinishedBatch)
		t.Run("終わった試行の遅れた成功は、復旧の後の連続失敗を戻さない", runPollIgnoresFinishedBatchSuccess)
		t.Run("通常の受信の遅れた失敗は、復旧の後なら数える", runPollCountsOlderFailureAfterRecovery)
		t.Run("通常の受信の遅れた成功は、復旧の後なら連続失敗を戻す", runPollCountsOlderSuccessAfterRecovery)
		t.Run("試行を処理へ渡している途中で1件が成功しても、残りを待つ", runPollCountsProbeBeforeDispatch)
		t.Run("上限より少なく届いた試行は、届いた分の成功で復旧する", runPollRecoversFromPartialBatch)
		t.Run("試行のReceiveが失敗するとOpenへ戻り、cooldownの後に次の試行を受信する", runPollReopensOnProbeReceiveError)
		t.Run("同じキーの処理が先に終わっても復旧せず、試行の完了で復旧する", runPollSameKeyProbe)
		t.Run("試行の結果を待つ間に停止を要求されると、待たずに戻る", runPollStopsWhileProbing)
		t.Run("試行の1件がFatalになると、残りを待たずに戻る", runPollStopsOnProbeFatal)

		t.Run("遮断が無効なら待機を倍々に伸ばし1秒間隔で頭打ちになる", func(t *testing.T) {
			t.Parallel()

			want := []time.Duration{0, 100 * ms, 300 * ms, 700 * ms, 1500 * ms, 2500 * ms, 3500 * ms, 4500 * ms}

			assertReceivedAt(t, 0, 5*time.Second, want, fail)
		})

		t.Run("受信エラーでOpenになった回はcooldownだけを待つ", func(t *testing.T) {
			t.Parallel()

			want := []time.Duration{0, 100 * ms, 300 * ms, 10300 * ms, 20300 * ms}

			assertReceivedAt(t, 3, 25*time.Second, want, fail)
		})

		t.Run("空の受信で待機が初回の長さに戻る", func(t *testing.T) {
			t.Parallel()

			want := []time.Duration{0, 100 * ms, 300 * ms, 300 * ms, 400 * ms}

			assertReceivedAt(t, 0, 550*ms, want, fail, fail, receiveStep{}, fail)
		})

		t.Run("処理に失敗するメッセージの受信でも待機が初回の長さに戻る", func(t *testing.T) {
			t.Parallel()

			want := []time.Duration{0, 100 * ms, 300 * ms, 300 * ms, 400 * ms}

			assertReceivedAt(t, 0, 550*ms, want, fail, fail, message, fail)
		})

		t.Run("待機の途中で停止を要求されるとすぐに終わる", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				r, _ := newPoll(t, baseSettings(), retryable, fail)
				ctx, cancel := context.WithTimeout(context.Background(), 1600*ms)
				defer cancel()

				r.poll(ctx, ctx)

				assert.Equal(t, 1600*ms, time.Since(start))
			})
		})

		t.Run("受信エラーが続いても待機が進捗の期限より短ければHealthyを保つ", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				set := baseSettings()
				set.ProgressStaleAfter = 1100 * ms
				r, _ := newPoll(t, set, retryable, fail)
				ctx, cancel := context.WithCancel(context.Background())
				r.e.active.Store(true)
				done := make(chan struct{})
				go func() {
					r.poll(ctx, ctx)
					close(done)
				}()

				for range 100 {
					time.Sleep(99 * ms)
					synctest.Wait()
					assert.True(t, r.e.Healthy())
				}

				cancel()
				<-done
			})
		})

		t.Run("停止を要求されると、処理中のメッセージを待たずに戻る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer resumeAndWait(release)
				f := testkit.NewFake()
				f.Enqueue(bw.Message{ID: "a"})
				w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error {
					<-release
					return nil
				})}
				r := newRun(newTestEngine(t, baseSettings(), w), w)
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() {
					r.poll(ctx, ctx)
					close(done)
				}()
				synctest.Wait()

				stopped := time.Now()
				cancel()
				<-done

				assert.Zero(t, time.Since(stopped))
				assert.Len(t, r.inflight, 1)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機の途中でFatalになるとすぐに終わる", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				fatal := handlerFunc(func(context.Context, bw.Message) error {
					time.Sleep(50 * ms)
					return apperror.ErrFatal
				})
				start := time.Now()
				r, calls := newPoll(t, baseSettings(), fatal, message, fail)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				r.cancel = cancel

				r.poll(ctx, ctx)
				synctest.Wait()

				require.ErrorIs(t, r.fatalErr(), apperror.ErrFatal)
				assert.Equal(t, 50*ms, time.Since(start))
				assert.Len(t, *calls, 2)
			})
		})
	})
}

func Test_run_waitReceiveBackoff(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		w := testWorker{name: "w", cons: testkit.NewFake(), handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		set := baseSettings()
		set.CircuitFailureThreshold = 1
		return newRun(newTestEngine(t, set, w), w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Closedなら連続回数に応じた時間を待ってtrueを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r, start := newTestRun(t), time.Now()

				assert.True(t, r.waitReceiveBackoff(context.Background(), 2))

				assert.Equal(t, 400*time.Millisecond, time.Since(start))
			})
		})

		t.Run("Openなら待たずにtrueを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r, start := newTestRun(t), time.Now()
				r.cb.onFailure(nil)

				assert.True(t, r.waitReceiveBackoff(context.Background(), 2))

				assert.Zero(t, time.Since(start))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctxがキャンセル済みなら待たずにfalseを返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r, start := newTestRun(t), time.Now()
				ctx, cancel := context.WithCancel(context.Background())
				cancel()

				assert.False(t, r.waitReceiveBackoff(ctx, 2))

				assert.Zero(t, time.Since(start))
			})
		})
	})
}

func Test_run_process(t *testing.T) {
	t.Parallel()

	// process は poll loop が in-flight トークンを計上した後に呼ばれるため、同じ前提を作ってから呼ぶ。
	newDispatchedRun := func(t *testing.T, set Settings, f *testkit.Fake, h bw.Handler) *run {
		t.Helper()
		w := testWorker{name: "w", cons: f, handler: h}
		r := newRun(newTestEngine(t, set, w), w)
		r.inflight <- struct{}{}
		r.wg.Add(1)
		return r
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Handle 成功時は Ack し in-flight と同時実行スロットを解放する", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			r := newDispatchedRun(t, baseSettings(), f, handlerFunc(func(context.Context, bw.Message) error { return nil }))

			r.process(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.Equal(t, []string{"a"}, f.AckedIDs())
			assert.Empty(t, r.inflight)
			assert.Empty(t, r.conc)
		})

		t.Run("停止後の未着手は、差し戻すだけで件数には数えない", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			handled := false
			r := newDispatchedRun(t, baseSettings(), f, handlerFunc(func(context.Context, bw.Message) error {
				handled = true
				return nil
			}))
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			r.e.met = metrics.WorkerMetrics
			stopping := make(chan struct{})
			close(stopping)
			r.stopping = stopping
			close(r.intakeClosed)

			r.process(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.False(t, handled)
			assert.Empty(t, f.AckedIDs())
			assert.Equal(t, []string{"a"}, f.NackedIDs())
			assert.False(t, f.NackBackoffApplied("a"))
			for _, name := range []string{"worker.processed", "worker.failed", "worker.retried", "worker.dlq"} {
				assert.Equal(t, int64(-1), metrics.CounterValue(t, name), name)
			}
		})

		t.Run("Handle が retryable を返した場合は Nack する", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			r := newDispatchedRun(t, baseSettings(), f, handlerFunc(func(context.Context, bw.Message) error {
				return xerrors.Wrap(apperror.ErrRetryable, "temporary")
			}))

			r.process(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.Equal(t, []string{"a"}, f.NackedIDs())
			assert.Empty(t, f.AckedIDs())
			assert.Empty(t, r.inflight)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止中は Handle せずに差し戻し、in-flight を解放する", func(t *testing.T) {
			t.Parallel()

			handled := false
			f := testkit.NewFake()
			set := baseSettings()
			set.Concurrency = 1
			r := newDispatchedRun(t, set, f, handlerFunc(func(context.Context, bw.Message) error {
				handled = true
				return nil
			}))
			r.conc <- struct{}{} // 同時実行上限を埋め、select の ready を停止のみに固定する
			stopping := make(chan struct{})
			close(stopping)
			r.stopping = stopping
			close(r.intakeClosed)

			r.process(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.False(t, handled)
			assert.Empty(t, f.AckedIDs())
			assert.Equal(t, []string{"a"}, f.NackedIDs())
			assert.False(t, f.NackBackoffApplied("a"))
			assert.Empty(t, r.inflight)
		})

		t.Run("通信中の Extend を待つ間に drain の期限が来たら Ack しない", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				mc := mock_worker.NewMockConsumer(gomock.NewController(t))
				mc.EXPECT().Extend(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, bw.Message, time.Duration) error {
						time.Sleep(5 * time.Second)
						return nil
					},
				)
				set := baseSettings()
				set.ExtendInterval = time.Second
				w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error {
					time.Sleep(1500 * time.Millisecond)
					return nil
				})}
				r := newRun(newTestEngine(t, set, w), w)
				r.inflight <- struct{}{}
				r.wg.Add(1)
				deadline := time.Now().Add(3 * time.Second)
				r.drainDeadline = deadline

				m := bw.Message{ID: "a"}
				r.process(context.Background(), delivery{msg: m, stopExtend: r.startHeartbeat(context.Background(), m)})

				assert.True(t, time.Now().After(deadline))
				assert.Empty(t, r.inflight)
			})
		})
	})
}

func Test_run_beginHandle(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		w := testWorker{name: "w", cons: testkit.NewFake(), handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		set := baseSettings()
		set.Concurrency = 1
		return newRun(newTestEngine(t, set, w), w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止していなければ、枠を取って true を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			r.stopping = make(chan struct{})

			assert.True(t, r.beginHandle(context.Background(), bw.Message{ID: "a"}))
			assert.Len(t, r.conc, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("枠の空きと停止が同時なら、枠を持たずに false を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			stopping := make(chan struct{})
			close(stopping)
			r.stopping = stopping

			for range 100 { // どちらの case も選ばれるまで繰り返す
				require.False(t, r.beginHandle(context.Background(), bw.Message{ID: "a"}))
				require.Empty(t, r.conc)
			}
		})

		t.Run("枠を取った後の警告を出す間に停止が来ても、枠を返して false を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			r.e.set.ReceiveCountWarnThreshold = 1
			stopping := make(chan struct{})
			r.stopping = stopping
			logger := mock_logging.NewMockLogger(gomock.NewController(t))
			logger.EXPECT().Named("worker.poison").Return(logger)
			logger.EXPECT().Warn(gomock.Any(), gomock.Any(), gomock.Any()).Do(
				func(context.Context, string, ...*logging.Field) { close(stopping) },
			)
			r.e.log = logger

			assert.False(t, r.beginHandle(context.Background(), bw.Message{ID: "a", ReceiveCount: 1}))
			assert.Empty(t, r.conc)
		})
	})
}

func Test_run_returnUnstarted(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T, cons bw.Consumer, logger logging.Logger) *run {
		t.Helper()
		w := testWorker{name: "w", cons: cons, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
		require.NoError(t, err)
		return newRun(eng, w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("処理の件数には数えない", func(t *testing.T) {
			t.Parallel()

			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			r := newTestRun(t, testkit.NewFake(), logging.NewTestLogger(t))
			r.e.met = metrics.WorkerMetrics
			close(r.intakeClosed)

			r.returnUnstarted(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.processed"))
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.failed"))
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.retried"))
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("poll loop が戻るのを待ってから、遅延なしで差し戻す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := testkit.NewFake()
				logger, observed := logging.NewObservedTestLogger(t)
				r := newTestRun(t, f, logger)
				go r.returnUnstarted(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})
				synctest.Wait()
				nackedEarly := f.NackedIDs()

				close(r.intakeClosed)
				synctest.Wait()

				assert.Empty(t, nackedEarly)
				assert.Equal(t, []string{"a"}, f.NackedIDs())
				assert.False(t, f.NackBackoffApplied("a"))
				assert.Zero(t, observed.Len())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("drain の期限を過ぎていれば、差し戻さずに警告を残す", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			r := newTestRun(t, mock_worker.NewMockConsumer(gomock.NewController(t)), logger)
			close(r.intakeClosed)
			expireDrain(r)

			r.returnUnstarted(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.Equal(t, 1, observed.FilterMessage("drain deadline passed, nack skipped").Len())
		})

		t.Run("差し戻しに失敗した場合はエラーログに残す", func(t *testing.T) {
			t.Parallel()

			mc := mock_worker.NewMockConsumer(gomock.NewController(t))
			mc.EXPECT().Nack(gomock.Any(), gomock.Any()).Return(xerrors.New("nack boom"))
			logger, observed := logging.NewObservedTestLogger(t)
			r := newTestRun(t, mc, logger)
			close(r.intakeClosed)

			r.returnUnstarted(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})

			assert.Equal(t, 1, observed.FilterMessage("nack error").Len())
		})

		t.Run("延長が止まるのを待つ間に drain の期限が来たら、差し戻さずに警告を残す", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			r := newTestRun(t, mock_worker.NewMockConsumer(gomock.NewController(t)), logger)
			close(r.intakeClosed)

			r.returnUnstarted(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: func() { expireDrain(r) }})

			assert.Equal(t, 1, observed.FilterMessage("drain deadline passed, nack skipped").Len())
		})
	})
}

// noExtend は、可視性を延長していない delivery の停止関数です。
func noExtend() {}

// expireDrain は、context が有効なまま、drain の期限だけを過ぎた状態にします。
func expireDrain(r *run) {
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	r.drainDeadline = time.Now()
}

func Test_run_startDrain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("現在時刻から DrainTimeout 後を期限として返し、確定の判定に使う", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				w := testWorker{name: "w", cons: testkit.NewFake(), handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
				r := newRun(newTestEngine(t, baseSettings(), w), w)
				began := time.Now()

				deadline := r.startDrain()

				assert.Equal(t, began.Add(r.e.set.DrainTimeout), deadline)
				assert.True(t, r.canSettle(context.Background()))
				time.Sleep(r.e.set.DrainTimeout)
				assert.False(t, r.canSettle(context.Background()))
			})
		})
	})
}

func Test_run_canSettle(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		w := testWorker{name: "w", cons: testkit.NewFake(), handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		return newRun(newTestEngine(t, baseSettings(), w), w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限が決まるまでは true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, newTestRun(t).canSettle(context.Background()))
		})

		t.Run("期限の前は true、期限ちょうどからは false を返す", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newTestRun(t)
				deadline := time.Now().Add(time.Second)
				r.drainDeadline = deadline

				time.Sleep(time.Second - time.Nanosecond)
				assert.True(t, r.canSettle(context.Background()))
				time.Sleep(time.Nanosecond)
				assert.False(t, r.canSettle(context.Background()))
			})
		})

		t.Run("期限の前でも、ctx がキャンセル済みなら false を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			assert.False(t, newTestRun(t).canSettle(ctx))
		})
	})
}

func Test_run_warnUnsettled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メッセージを特定できる警告を 1 件残す", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			w := testWorker{name: "w", cons: testkit.NewFake(), handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)

			newRun(eng, w).warnUnsettled(context.Background(), bw.Message{ID: "a"}, "ack skipped")

			entries := observed.FilterMessage("ack skipped").All()
			require.Len(t, entries, 1)
			assert.Equal(t, "warn", entries[0].Level.String())
			assert.Equal(t, "a", entries[0].ContextMap()[logging.MessageIDKey])
		})
	})
}

func Test_run_finishMessage(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T) *run {
		t.Helper()
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		r := newRun(newTestEngine(t, baseSettings(), w), w)
		r.inflight <- struct{}{}
		r.wg.Add(1)
		return r
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("in-flight を解放し poll loop へ空きを通知して drain 待ちを解く", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)

			r.finishMessage(context.Background())

			assert.Empty(t, r.inflight)
			assert.Len(t, r.slotFreed, 1)

			waited := make(chan struct{})
			go func() { r.wg.Wait(); close(waited) }()
			select {
			case <-waited:
			case <-time.After(eventually):
				t.Fatal("WaitGroup が解放されず drain が待ち続ける")
			}
		})

		t.Run("通知が既に積まれている場合はブロックせず解放だけ行う", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t)
			r.slotFreed <- struct{}{} // 容量 1 を先に埋め、通知を捨てる経路へ落とす

			r.finishMessage(context.Background())

			assert.Empty(t, r.inflight)
			assert.Len(t, r.slotFreed, 1)
		})
	})
}

func Test_run_safeHandle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Handle が成功した場合は nil を返す", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, baseSettings(), w), w)

			require.NoError(t, r.safeHandle(context.Background(), bw.Message{ID: "a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Handle のエラーはそのまま返す", func(t *testing.T) {
			t.Parallel()

			boom := xerrors.New("handler boom")
			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return boom })}
			r := newRun(newTestEngine(t, baseSettings(), w), w)

			require.ErrorIs(t, r.safeHandle(context.Background(), bw.Message{ID: "a"}), boom)
		})

		t.Run("Handle が panic した場合は retryable へ変換し、panic の値を伝播もログもせず、型とスタックを残す", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLoggerWithCaller(t)
			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error {
				return panicInHandler()
			})}
			eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)
			r := newRun(eng, w)

			gotErr := r.safeHandle(context.Background(), bw.Message{ID: "a"})

			require.ErrorIs(t, gotErr, apperror.ErrRetryable)
			assert.NotContains(t, gotErr.Error(), "secret boom")
			entries := observed.FilterMessage("panic recovered in handler").All()
			require.Len(t, entries, 1)
			assert.Contains(t, entries[0].Caller.Function, "safeHandle")
			assertPanicFields(t, entries[0].ContextMap(), "panicInHandler")
		})
	})
}

func panicInHandler() error { panic("secret boom") }

func assertPanicFields(t *testing.T, fields map[string]any, frame string) {
	t.Helper()
	logged, err := json.Marshal(fields)
	require.NoError(t, err)
	assert.NotContains(t, string(logged), "secret boom")
	assert.Equal(t, "panic: string", fields[logging.PanicKey])
	assert.Equal(t, "a", fields[logging.MessageIDKey])
	stack, ok := fields[logging.InternalStackTraceKey].([]any)
	require.True(t, ok)
	assert.Contains(t, fmt.Sprint(stack...), frame)
}

func Test_run_recovered(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した文でログと retryable な error を作り、panic の値はどちらにも出さない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLoggerWithCaller(t)
			w := testWorker{name: "w", cons: testkit.NewFake()}
			eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)
			r := newRun(eng, w)

			gotErr := r.recovered(context.Background(), bw.Message{ID: "a", ReceiveCount: 2}, "secret boom", "panic recovered in somewhere")

			require.ErrorIs(t, gotErr, apperror.ErrRetryable)
			require.ErrorContains(t, gotErr, "panic recovered in somewhere")
			assert.NotContains(t, gotErr.Error(), "secret boom")
			entries := observed.FilterMessage("panic recovered in somewhere").All()
			require.Len(t, entries, 1)
			assert.Equal(t, "worker.recover", entries[0].LoggerName)
			assert.Equal(t, "error", entries[0].Level.String())
			assert.Contains(t, entries[0].Caller.Function, "Test_run_recovered")
			fields := entries[0].ContextMap()
			assertPanicFields(t, fields, "Test_run_recovered")
			assert.Equal(t, "w", fields[logging.WorkerNameKey])
			assert.EqualValues(t, 2, fields[logging.ReceiveCountKey])
		})
	})
}

func Test_run_safeFail(t *testing.T) {
	t.Parallel()

	message, cause := bw.Message{ID: "a"}, xerrors.Wrap(apperror.ErrPermanent, "bad message")

	newFailingRun := func(t *testing.T, logger logging.Logger, fail func() error) *run {
		t.Helper()
		fh := mock_worker.NewMockFailureHandler(gomock.NewController(t))
		fh.EXPECT().Fail(gomock.Any(), message, cause).DoAndReturn(
			func(context.Context, bw.Message, error) error { return fail() },
		)
		w := testWorker{name: "w", cons: testkit.NewFake(), failure: fh}
		eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
		require.NoError(t, err)
		return newRun(eng, w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退避に成功した場合は nil を返す", func(t *testing.T) {
			t.Parallel()

			r := newFailingRun(t, logging.NewTestLogger(t), func() error { return nil })

			require.NoError(t, r.safeFail(context.Background(), message, cause))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("FailureHandler のエラーはそのまま返す", func(t *testing.T) {
			t.Parallel()

			boom := xerrors.New("failure boom")
			r := newFailingRun(t, logging.NewTestLogger(t), func() error { return boom })

			require.ErrorIs(t, r.safeFail(context.Background(), message, cause), boom)
		})

		t.Run("FailureHandler が panic した場合は error を返し、panic の値を伝播もログもせず、型とスタックを残す", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLoggerWithCaller(t)
			r := newFailingRun(t, logger, panicInFailureHandler)

			gotErr := r.safeFail(context.Background(), message, cause)

			require.ErrorIs(t, gotErr, apperror.ErrRetryable)
			assert.NotContains(t, gotErr.Error(), "secret boom")
			entries := observed.FilterMessage("panic recovered in failure handler").All()
			require.Len(t, entries, 1)
			assert.Contains(t, entries[0].Caller.Function, "safeFail")
			assertPanicFields(t, entries[0].ContextMap(), "panicInFailureHandler")
		})
	})
}

func panicInFailureHandler() error { panic("secret boom") }

func Test_run_startHeartbeat(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止関数を呼ばなくても、ctxのキャンセルでハートビートのgoroutineが終わる", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { // goroutine が残っていれば、ここで失敗する
				set := baseSettings()
				set.ExtendInterval = time.Hour
				w := testWorker{
					name: "w", cons: mock_worker.NewMockConsumer(gomock.NewController(t)),
					handler: handlerFunc(func(context.Context, bw.Message) error { return nil }),
				}
				r := newRun(newTestEngine(t, set, w), w)
				ctx, cancel := context.WithCancel(context.Background())

				_ = r.startHeartbeat(ctx, bw.Message{ID: "a"})
				cancel()
			})
		})

		t.Run("ExtendIntervalが0以下の場合はハートビートを起動しない", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			set := baseSettings()
			set.ExtendInterval = 0
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, set, w), w)

			stop := r.startHeartbeat(context.Background(), bw.Message{ID: "a"})
			stop()

			assert.Equal(t, 0, f.ExtendCount("a"))
		})

		t.Run("ctx が有効でも、drain の期限を過ぎたら延長せずに終わる", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				mc := mock_worker.NewMockConsumer(gomock.NewController(t))
				mc.EXPECT().Extend(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil) // 期限の前の 1 回だけ
				set := baseSettings()
				set.ExtendInterval = 10 * time.Second
				w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
				r := newRun(newTestEngine(t, set, w), w)
				deadline := time.Now().Add(15 * time.Second)
				r.drainDeadline = deadline

				stop := r.startHeartbeat(context.Background(), bw.Message{ID: "a"})
				time.Sleep(35 * time.Second)
				stop()
			})
		})

		t.Run("周期の 2 倍の延長を要求する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var requested []time.Duration
				mc := mock_worker.NewMockConsumer(gomock.NewController(t))
				mc.EXPECT().Extend(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ bw.Message, d time.Duration) error {
						requested = append(requested, d)
						return nil
					},
				)
				set := baseSettings()
				set.ExtendInterval = 10 * time.Second
				w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
				r := newRun(newTestEngine(t, set, w), w)

				stop := r.startHeartbeat(context.Background(), bw.Message{ID: "a"})
				time.Sleep(15 * time.Second)
				stop()

				assert.Equal(t, []time.Duration{20 * time.Second}, requested)
			})
		})

		t.Run("停止関数は、2 回目も同じく止まった状態で返る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				set := baseSettings()
				set.ExtendInterval = time.Second
				w := testWorker{
					name: "w", cons: mock_worker.NewMockConsumer(gomock.NewController(t)),
					handler: handlerFunc(func(context.Context, bw.Message) error { return nil }),
				}
				r := newRun(newTestEngine(t, set, w), w)

				stop := r.startHeartbeat(context.Background(), bw.Message{ID: "a"})
				stop()
				assert.NotPanics(t, stop)

				time.Sleep(3 * time.Second)
			})
		})
	})
}

func Test_run_extend(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T, cons bw.Consumer, logger logging.Logger) (*run, *otelmetrics.ObservedWorkerMetrics) {
		t.Helper()
		metrics := otelmetrics.NewObservedWorkerMetrics(t)
		set := baseSettings()
		set.ExtendInterval = 10 * time.Second
		w := testWorker{name: "w", cons: cons, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		eng, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logger)
		require.NoError(t, err)
		return newRun(eng, w), metrics
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("周期の 2 倍へ延長し、続けてよいことを返す", func(t *testing.T) {
			t.Parallel()

			mc := mock_worker.NewMockConsumer(gomock.NewController(t))
			mc.EXPECT().Extend(gomock.Any(), bw.Message{ID: "a"}, 20*time.Second).Return(nil)
			r, _ := newTestRun(t, mc, logging.NewTestLogger(t))

			assert.True(t, r.extend(context.Background(), bw.Message{ID: "a"}, make(chan struct{})))
		})

		t.Run("停止を指示された後は延長しない", func(t *testing.T) {
			t.Parallel()

			r, _ := newTestRun(t, mock_worker.NewMockConsumer(gomock.NewController(t)), logging.NewTestLogger(t))
			done := make(chan struct{})
			close(done)

			assert.False(t, r.extend(context.Background(), bw.Message{ID: "a"}, done))
		})

		t.Run("drain の期限を過ぎたら延長しない", func(t *testing.T) {
			t.Parallel()

			r, _ := newTestRun(t, mock_worker.NewMockConsumer(gomock.NewController(t)), logging.NewTestLogger(t))
			expireDrain(r)

			assert.False(t, r.extend(context.Background(), bw.Message{ID: "a"}, make(chan struct{})))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("延長に失敗したら、記録して続ける", func(t *testing.T) {
			t.Parallel()

			mc := mock_worker.NewMockConsumer(gomock.NewController(t))
			mc.EXPECT().Extend(gomock.Any(), gomock.Any(), gomock.Any()).Return(xerrors.New("extend boom"))
			logger, observed := logging.NewObservedTestLogger(t)
			r, metrics := newTestRun(t, mc, logger)

			assert.True(t, r.extend(context.Background(), bw.Message{ID: "a"}, make(chan struct{})))
			assert.Equal(t, 1, observed.FilterMessage("extend failed").Len())
			assert.Equal(t, int64(1), metrics.CounterValue(t, "worker.extend_errors"))
		})

		t.Run("延長の途中で ctx がキャンセルされたら、記録せずに終わる", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			mc := mock_worker.NewMockConsumer(gomock.NewController(t))
			mc.EXPECT().Extend(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(context.Context, bw.Message, time.Duration) error {
					cancel()
					return ctx.Err()
				},
			)
			logger, observed := logging.NewObservedTestLogger(t)
			r, metrics := newTestRun(t, mc, logger)

			assert.False(t, r.extend(ctx, bw.Message{ID: "a"}, make(chan struct{})))
			assert.Zero(t, observed.Len())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.extend_errors"))
		})
	})
}

func Test_run_handleResult(t *testing.T) {
	t.Parallel()

	permErr := xerrors.Wrap(apperror.ErrPermanent, "bad message")

	// newExpiredRun は、context が有効なまま drain の期限を過ぎた run を作ります。Consumer と退避先は、呼ばれると失敗します。
	newExpiredRun := func(t *testing.T, logger logging.Logger) (*run, *otelmetrics.ObservedWorkerMetrics) {
		t.Helper()
		ctrl := gomock.NewController(t)
		metrics := otelmetrics.NewObservedWorkerMetrics(t)
		w := testWorker{
			name: "w", cons: mock_worker.NewMockConsumer(ctrl), failure: mock_worker.NewMockFailureHandler(ctrl),
			handler: handlerFunc(func(context.Context, bw.Message) error { return nil }),
		}
		engine, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logger)
		require.NoError(t, err)
		r := newRun(engine, w)
		expireDrain(r)
		return r, metrics
	}

	// beginProbe は、1 件が届いた試行の結果待ちにします。
	beginProbe := func(t *testing.T, r *run) *probeBatch {
		t.Helper()
		r.cb.onFailure(nil)
		r.cb.toHalfOpen()
		probe := r.cb.beginProbe()
		require.NotNil(t, probe)
		r.cb.probeReceived(probe, 1)
		return probe
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退避先未設定なら削除せずブローカーへ委ねて半開状態を終了する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			logger, observed := logging.NewObservedTestLogger(t)
			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			engine, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logger)
			require.NoError(t, err)
			r := newRun(engine, w)
			probe := beginProbe(t, r)

			r.handleResult(ctx, delivery{msg: bw.Message{ID: "a"}, probe: probe, stopExtend: noExtend}, permErr)

			assert.Empty(t, f.AckedIDs())
			assert.Empty(t, f.NackedIDs())
			assert.Equal(t, phaseClosed, r.cb.phaseNow())
			assert.Equal(t, 1, observed.FilterMessage("permanent failure, deferred to broker redrive").Len())
			assert.Zero(t, observed.FilterMessage("permanent failure, routed to dead-letter").Len())
			assert.Equal(t, int64(1), metrics.CounterValue(t, "worker.failed"))
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("試行のPermanentは、退避に成功すればAckし、成功に数えてClosedへ戻る", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			w := testWorker{name: "w", cons: f, failure: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			engine, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logging.NewTestLogger(t))
			require.NoError(t, err)
			r := newRun(engine, w)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, probe: beginProbe(t, r), stopExtend: noExtend}, permErr)

			assert.Equal(t, []string{"a"}, f.AckedIDs())
			assert.Empty(t, f.NackedIDs())
			assert.Equal(t, phaseClosed, r.cb.phaseNow())
			assert.Equal(t, int64(1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("試行のPermanentは、退避の後のAckに失敗しても成功に数えてClosedへ戻る", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mc := mock_worker.NewMockConsumer(ctrl)
			mc.EXPECT().Ack(gomock.Any(), gomock.Any()).Return(xerrors.New("broker unreachable"))
			fh := mock_worker.NewMockFailureHandler(ctrl)
			fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			w := testWorker{name: "w", cons: mc, failure: fh, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, set, w), w)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, probe: beginProbe(t, r), stopExtend: noExtend}, permErr)

			assert.Equal(t, phaseClosed, r.cb.phaseNow())
		})

		t.Run("試行の処理が成功すれば、Ackに失敗しても成功に数えてClosedへ戻る", func(t *testing.T) {
			t.Parallel()

			mc := mock_worker.NewMockConsumer(gomock.NewController(t))
			mc.EXPECT().Ack(gomock.Any(), gomock.Any()).Return(xerrors.New("broker unreachable"))
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, set, w), w)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, probe: beginProbe(t, r), stopExtend: noExtend}, nil)

			assert.Equal(t, phaseClosed, r.cb.phaseNow())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試行のPermanentは、退避に失敗すればAckせず、失敗に数えてOpenへ戻る", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			fh := mock_worker.NewMockFailureHandler(ctrl)
			fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).Return(xerrors.New("dead-letter store down"))

			f := testkit.NewFake()
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			w := testWorker{name: "w", cons: f, failure: fh, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			engine, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logging.NewTestLogger(t))
			require.NoError(t, err)
			r := newRun(engine, w)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, probe: beginProbe(t, r), stopExtend: noExtend}, permErr)

			assert.Empty(t, f.AckedIDs())
			assert.Empty(t, f.NackedIDs()) // Nack もしない（暗黙の再配送へ委ねる）
			assert.Equal(t, phaseOpen, r.cb.phaseNow())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("通常の受信のPermanentも、退避に失敗すればAckせず、失敗に数える", func(t *testing.T) {
			t.Parallel()

			fh := mock_worker.NewMockFailureHandler(gomock.NewController(t))
			fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).Return(xerrors.New("dead-letter store down"))
			f := testkit.NewFake()
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			w := testWorker{name: "w", cons: f, failure: fh, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			engine, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logging.NewTestLogger(t))
			require.NoError(t, err)
			r := newRun(engine, w)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, permErr)

			assert.Empty(t, f.AckedIDs())
			assert.Empty(t, f.NackedIDs())
			assert.Equal(t, phaseOpen, r.cb.phaseNow())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("退避先が panic した場合も、Ackせず、失敗に数え、退避した件数に数えない", func(t *testing.T) {
			t.Parallel()

			fh := mock_worker.NewMockFailureHandler(gomock.NewController(t))
			fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(context.Context, bw.Message, error) error { return panicInFailureHandler() },
			)
			f := testkit.NewFake()
			set := baseSettings()
			set.CircuitFailureThreshold = 1
			w := testWorker{name: "w", cons: f, failure: fh}
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			engine, err := New([]bw.Worker{w}, set, observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logging.NewTestLogger(t))
			require.NoError(t, err)
			r := newRun(engine, w)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, permErr)

			assert.Empty(t, f.AckedIDs())
			assert.Empty(t, f.NackedIDs())
			assert.Equal(t, phaseOpen, r.cb.phaseNow())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("drainの期限の後は、成功を伝えず、処理済みに数えない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			r, metrics := newExpiredRun(t, logger)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, nil)

			assert.Equal(t, 1, observed.FilterMessage("drain deadline passed, ack skipped").Len())
			assert.Equal(t, 1, observed.Len())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.processed"))
		})

		t.Run("drainの期限の後は、再試行できる失敗を差し戻さず、再試行に数えない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			r, metrics := newExpiredRun(t, logger)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, apperror.ErrRetryable)

			assert.Equal(t, 1, observed.FilterMessage("drain deadline passed, nack skipped").Len())
			assert.Equal(t, 1, observed.Len())
			assert.Equal(t, int64(1), metrics.CounterValue(t, "worker.failed"))
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.retried"))
		})

		t.Run("drainの期限の後は、Permanentを退避せず、退避に数えない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			r, metrics := newExpiredRun(t, logger)

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, permErr)

			assert.Equal(t, 1, observed.FilterMessage("drain deadline passed, dead-letter routing skipped").Len())
			assert.Equal(t, 1, observed.Len())
			assert.Equal(t, int64(-1), metrics.CounterValue(t, "worker.dlq"))
		})

		t.Run("退避が成功した後に期限が来たら、退避に数え、Ackだけを省く", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			fh := mock_worker.NewMockFailureHandler(ctrl)
			logger, observed := logging.NewObservedTestLogger(t)
			metrics := otelmetrics.NewObservedWorkerMetrics(t)
			w := testWorker{
				name: "w", cons: mock_worker.NewMockConsumer(ctrl), failure: fh,
				handler: handlerFunc(func(context.Context, bw.Message) error { return nil }),
			}
			engine, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), metrics.WorkerMetrics, logger)
			require.NoError(t, err)
			r := newRun(engine, w)
			fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, bw.Message, error) error {
				expireDrain(r)
				return nil
			})

			r.handleResult(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}, permErr)

			assert.Equal(t, 1, observed.FilterMessage("drain deadline passed, ack skipped").Len())
			assert.Equal(t, 1, observed.FilterMessage("permanent failure, routed to dead-letter").Len())
			assert.Equal(t, int64(1), metrics.CounterValue(t, "worker.dlq"))
		})
	})
}

func Test_run_ack(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Ack が成功した場合はエラーログを出さない", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)
			r := newRun(eng, w)

			assert.True(t, r.ack(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend}))

			assert.Equal(t, []string{"a"}, f.AckedIDs())
			assert.Zero(t, observed.FilterMessage("ack error").Len())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Ack が失敗した場合はエラーログに残す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mc := mock_worker.NewMockConsumer(ctrl)
			mc.EXPECT().Ack(gomock.Any(), gomock.Any()).Return(xerrors.New("ack boom"))

			logger, observed := logging.NewObservedTestLogger(t)
			w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			eng, err := New([]bw.Worker{w}, baseSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)
			r := newRun(eng, w)

			assert.True(t, r.ack(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: noExtend})) // 失敗しても、試みたことは変わらない

			assert.Equal(t, 1, observed.FilterMessage("ack error").Len())
		})
	})
}

func Test_run_nack(t *testing.T) {
	t.Parallel()

	// 再配送遅延は full jitter で散らされるため、値そのものではなく上限（指数 backoff の算出値）で判定する。
	backoffSettings := func() Settings {
		set := baseSettings()
		set.NackBackoffInitial = 10 * time.Millisecond
		set.NackBackoffMax = time.Second
		return set
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初回配送は初期 backoff を上限とする遅延つきで再配送する", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, backoffSettings(), w), w)

			r.nack(context.Background(), delivery{msg: bw.Message{ID: "a", ReceiveCount: 1}, stopExtend: noExtend})

			assert.Equal(t, []string{"a"}, f.NackedIDs())
			require.True(t, f.NackBackoffApplied("a"))
			assert.LessOrEqual(t, f.NackBackoffOf("a"), 10*time.Millisecond)
		})

		t.Run("再配送回数に応じて遅延の上限が指数的に伸びる", func(t *testing.T) {
			t.Parallel()

			f := testkit.NewFake()
			w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			r := newRun(newTestEngine(t, backoffSettings(), w), w)

			r.nack(context.Background(), delivery{msg: bw.Message{ID: "a", ReceiveCount: 3}, stopExtend: noExtend}) // attempt=2 -> 10ms * 2^2

			require.True(t, f.NackBackoffApplied("a"))
			assert.LessOrEqual(t, f.NackBackoffOf("a"), 40*time.Millisecond)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再配送が失敗した場合はエラーログに残す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mc := mock_worker.NewMockConsumer(ctrl)
			mc.EXPECT().NackWithBackoff(gomock.Any(), gomock.Any(), gomock.Any()).Return(xerrors.New("nack boom"))

			logger, observed := logging.NewObservedTestLogger(t)
			w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
			eng, err := New([]bw.Worker{w}, backoffSettings(), observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logger)
			require.NoError(t, err)
			r := newRun(eng, w)

			assert.True(t, r.nack(context.Background(), delivery{msg: bw.Message{ID: "a", ReceiveCount: 1}, stopExtend: noExtend}))

			assert.Equal(t, 1, observed.FilterMessage("nack error").Len())
		})

		t.Run("延長が止まるのを待つ間に drain の期限が来たら、差し戻さない", func(t *testing.T) {
			t.Parallel()

			w := testWorker{
				name: "w", cons: mock_worker.NewMockConsumer(gomock.NewController(t)),
				handler: handlerFunc(func(context.Context, bw.Message) error { return nil }),
			}
			r := newRun(newTestEngine(t, baseSettings(), w), w)

			assert.False(t, r.nack(context.Background(), delivery{msg: bw.Message{ID: "a"}, stopExtend: func() { expireDrain(r) }}))
		})
	})
}

func Test_run_drain(t *testing.T) {
	t.Parallel()

	newTestRun := func(t *testing.T, drainTimeout time.Duration) *run {
		t.Helper()
		f := testkit.NewFake()
		w := testWorker{name: "w", cons: f, handler: handlerFunc(func(context.Context, bw.Message) error { return nil })}
		set := baseSettings()
		set.DrainTimeout = drainTimeout
		return newRun(newTestEngine(t, set, w), w)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("in-flight の完了で期限を待たずに返る", func(t *testing.T) {
			t.Parallel()

			r := newTestRun(t, time.Hour) // タイムアウト経路で抜けたなら時間切れとして失敗する長さ
			r.wg.Add(1)

			done := make(chan struct{})
			go func() { r.drain(time.Now().Add(r.e.set.DrainTimeout)); close(done) }()
			r.wg.Done()

			select {
			case <-done:
			case <-time.After(eventually):
				t.Fatal("in-flight 完了後も drain が返らなかった")
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("in-flight が完了しない場合は、渡した期限で打ち切る", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newTestRun(t, time.Hour)
				r.wg.Add(1) // 完了しない in-flight を模す
				defer r.wg.Done()
				began := time.Now()

				r.drain(began.Add(time.Second))

				assert.Equal(t, time.Second, time.Since(began))
			})
		})
	})
}

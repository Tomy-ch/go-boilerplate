package worker

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	obstestkit "go-boilerplate/internal/observability/testkit"
	bw "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/pkg/xerrors"
)

// extendEvery10s は、延長が 10 秒ごとになる設定にします。
// 通信中の Extend を作るテストのほかは、延長の時刻と重ならないよう、5 秒ずらして操作します。
func extendEvery10s(set *Settings) {
	set.ExtendInterval = 10 * time.Second
	set.DrainTimeout = time.Minute
}

// after は、d だけ時間を進め、次に待つ所まで進めます。
func after(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func runLoopExtendsWhileWaitingForSlot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) {
			extendEvery10s(set)
			singleSlot(set)
		}, "a", "b")
		h.lease = 15 * time.Second
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		h.receive(bw.Message{ID: "b"})

		after(25 * time.Second)
		startedWhileWaiting := h.startedIDs()
		h.finish("a", nil)
		after(10 * time.Second)
		h.finish("b", nil)
		after(30 * time.Second)

		assert.Equal(t, []string{"a"}, startedWhileWaiting)
		assert.Equal(t, []string{"ack:a", "ack:b"}, h.settled())
		assert.Empty(t, h.lapsed)
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, h.extendedAt("a"))
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second}, h.extendedAt("b"))
	})
}

func runLoopExtendsWhileWaitingForSameKey(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "a", "b")
		h.lease = 15 * time.Second
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", PartitionKey: "k"}, bw.Message{ID: "b", PartitionKey: "k"})

		after(25 * time.Second)
		startedWhileWaiting := h.startedIDs()
		h.finish("a", nil)
		h.finish("b", nil)
		after(30 * time.Second)

		assert.Equal(t, []string{"a"}, startedWhileWaiting)
		assert.Equal(t, []string{"ack:a", "ack:b"}, h.settled())
		assert.Empty(t, h.lapsed)
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, h.extendedAt("b"))
	})
}

func runLoopExtendsWhileDeadLettering(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "a")
		h.onFail = func() error {
			time.Sleep(20 * time.Second)
			return nil
		}
		h.lease = 15 * time.Second
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})

		after(5 * time.Second)
		h.finish("a", apperror.ErrPermanent)
		after(50 * time.Second)

		assert.Equal(t, []string{"fail:a", "ack:a"}, h.settled())
		assert.Empty(t, h.lapsed)
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, h.extendedAt("a"))
	})
}

func runLoopExtendsWhileDraining(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) {
			extendEvery10s(set)
			singleSlot(set)
		}, "a", "b")
		h.gate = make(chan struct{})
		h.lease = 15 * time.Second
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		h.receive(bw.Message{ID: "b"})

		after(5 * time.Second)
		h.stop()
		after(20 * time.Second)
		close(h.gate)
		after(10 * time.Second)
		h.finish("a", nil)
		require.NoError(t, h.wait())
		after(30 * time.Second)

		assert.Equal(t, []string{"nack:b", "ack:a"}, h.settled())
		assert.Empty(t, h.lapsed)
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second}, h.extendedAt("a"))
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, h.extendedAt("b"))
	})
}

func runLoopDoesNotExtendWhileSettling(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "ok", "retry")
		h.onSettle = func(context.Context, string) { time.Sleep(20 * time.Second) }
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "ok"}, bw.Message{ID: "retry"})

		after(15 * time.Second)
		h.finish("ok", nil)
		h.finish("retry", apperror.ErrRetryable)
		after(30 * time.Second)

		assert.ElementsMatch(t, []string{"ack:ok", "backoff:retry"}, h.settled())
		assert.Equal(t, []time.Duration{10 * time.Second}, h.extendedAt("ok"))
		assert.Equal(t, []time.Duration{10 * time.Second}, h.extendedAt("retry"))
	})
}

func runLoopDoesNotExtendWhileReturningUnstarted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) {
			extendEvery10s(set)
			singleSlot(set)
		}, "a", "b")
		h.onSettle = func(context.Context, string) { time.Sleep(20 * time.Second) }
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		h.receive(bw.Message{ID: "b"})

		after(15 * time.Second)
		h.stop()
		settledAtStop := h.settled()
		after(15 * time.Second)

		assert.Equal(t, []string{"nack:b"}, settledAtStop)
		assert.Equal(t, []time.Duration{10 * time.Second}, h.extendedAt("b"))
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second}, h.extendedAt("a"))
	})
}

func runLoopDoesNotExtendWhenIntervalNonPositive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) { set.ExtendInterval = 0 }, "a")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})

		after(time.Hour)
		h.finish("a", nil)

		assert.Equal(t, []string{"ack:a"}, h.settled())
		assert.Empty(t, h.extendedAt("a"))
	})
}

func runLoopRecordsDeadLetterBeforeExtendReturns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "a")
		metrics := otelmetrics.NewObservedWorkerMetrics(t)
		logger, observed := logging.NewObservedTestLogger(t)
		h.r.e.met, h.r.e.log = metrics.WorkerMetrics, logger
		h.onExtend = func(ctx context.Context, _ bw.Message) error {
			<-ctx.Done()
			return ctx.Err()
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		after(10 * time.Second)

		h.finish("a", apperror.ErrPermanent)

		assert.Equal(t, []string{"fail:a"}, h.settled())
		assert.Equal(t, int64(1), metrics.CounterValue(t, "worker.dlq"))
		assert.Equal(t, 1, observed.FilterMessage("permanent failure, routed to dead-letter").Len())
	})
}

func runLoopSettlesAfterExtendReturns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "ok", "retry")
		respond := make(chan struct{})
		h.onExtend = func(context.Context, bw.Message) error {
			<-respond
			return nil
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "ok"}, bw.Message{ID: "retry"})
		after(10 * time.Second)

		h.finish("ok", nil)
		h.finish("retry", apperror.ErrRetryable)
		settledBeforeResponse := h.settled()
		close(respond)
		synctest.Wait()

		assert.Empty(t, settledBeforeResponse)
		assert.ElementsMatch(t, []string{"ack:ok", "backoff:retry"}, h.settled())
	})
}

func runLoopReturnsUnstartedAfterExtendReturns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) {
			extendEvery10s(set)
			singleSlot(set)
		}, "a", "b")
		respond := make(chan struct{})
		h.onExtend = func(context.Context, bw.Message) error {
			<-respond
			return nil
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		h.receive(bw.Message{ID: "b"})
		after(10 * time.Second)

		h.stop()
		settledBeforeResponse := h.settled()
		close(respond)
		synctest.Wait()

		assert.Empty(t, settledBeforeResponse)
		assert.Equal(t, []string{"nack:b"}, h.settled())
	})
}

func runLoopStopsExtendingWithoutFailureHandler(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "a")
		h.r.failure = nil
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})

		after(15 * time.Second)
		h.finish("a", apperror.ErrPermanent)
		after(30 * time.Second)
		h.stop()
		require.NoError(t, h.wait())

		assert.Empty(t, h.settled())
		assert.Equal(t, []time.Duration{10 * time.Second}, h.extendedAt("a"))
	})
}

func runLoopStopsExtendingWhenDeadLetterFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "a")
		h.onFail = func() error { return xerrors.New("dlq boom") }
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})

		after(15 * time.Second)
		h.finish("a", apperror.ErrPermanent)
		after(30 * time.Second)
		h.stop()
		require.NoError(t, h.wait())

		assert.Equal(t, []string{"fail:a"}, h.settled())
		assert.Equal(t, []time.Duration{10 * time.Second}, h.extendedAt("a"))
	})
}

func runLoopSurvivesFailureHandlerPanic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) {
			extendEvery10s(set)
			singleSlot(set)
		}, "a", "b", "c")
		h.onFail = func() error { panic("secret boom") }
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", PartitionKey: "k"}, bw.Message{ID: "b", PartitionKey: "k"})

		after(15 * time.Second)
		startedBefore := h.startedIDs()
		h.finish("a", apperror.ErrPermanent)
		after(30 * time.Second)
		h.finish("b", nil)
		inflight, conc := len(h.r.inflight), len(h.r.conc)
		h.receive(bw.Message{ID: "c"})
		h.finish("c", nil)
		h.stop()
		require.NoError(t, h.wait())

		assert.Equal(t, []string{"a"}, startedBefore)
		assert.Zero(t, inflight)
		assert.Zero(t, conc)
		assert.Equal(t, []string{"fail:a", "ack:b", "ack:c"}, h.settled())
		assert.Equal(t, []time.Duration{10 * time.Second}, h.extendedAt("a"))
	})
}

func runLoopHoldsInFlightUntilExtendReturns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, extendEvery10s, "a")
		h.r.failure = nil
		respond := make(chan struct{})
		h.onExtend = func(context.Context, bw.Message) error {
			<-respond
			return nil
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		after(10 * time.Second)

		h.finish("a", apperror.ErrPermanent)
		heldWhileExtending := len(h.r.inflight)
		close(respond)
		synctest.Wait()
		h.stop()
		require.NoError(t, h.wait())

		assert.Equal(t, 1, heldWhileExtending)
		assert.Empty(t, h.r.inflight)
	})
}

func runLoopStopsExtendingAtDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) {
			extendEvery10s(set)
			set.DrainTimeout = 20 * time.Second
		}, "a", "b")
		h.ignoreCtx = true
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", PartitionKey: "k"}, bw.Message{ID: "b", PartitionKey: "k"})

		after(5 * time.Second)
		h.stop()
		require.NoError(t, h.wait())
		after(30 * time.Second)

		assert.Equal(t, []string{"a"}, h.startedIDs())
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, h.extendedAt("a"))
		assert.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, h.extendedAt("b"))
	})
}

//nolint:paralleltest // otel グローバル状態(Propagator)を差し替えるため並列化不可
func TestEngine_traceContinuation(t *testing.T) {
	recorder := obstestkit.NewSpanRecorder(t)
	recorder.InstallGlobal(t, observability.NewTextMapPropagator())

	// produce は、送信元の span を始め、その trace ID と、それを載せたメッセージを返します。
	produce := func(id string) (string, bw.Message) {
		ctx, end := recorder.StartSpan(context.Background(), id)
		defer end()
		attrs := map[string]string{}
		observability.InjectTraceContextToCarrier(ctx, attrs)
		traceID, _ := obstestkit.SpanIDsOf(ctx)
		return traceID, bw.Message{ID: id, PartitionKey: "k", Attributes: attrs}
	}

	//nolint:paralleltest // 親が otel グローバル状態を差し替えるため並列化不可
	t.Run("正常系", func(t *testing.T) {
		//nolint:paralleltest // 親が otel グローバル状態を差し替えるため並列化不可
		t.Run("同じキーで続く 2 件の延長・処理・確定が、それぞれの送信元の trace に入る", func(t *testing.T) {
			traceA, a := produce("a")
			traceB, b := produce("b")
			require.NotEqual(t, traceA, traceB)

			synctest.Test(t, func(t *testing.T) {
				h := newDrainTest(t, extendEvery10s, "a", "b")
				var mu sync.Mutex
				seen := map[string]string{}
				note := func(ctx context.Context, call string) {
					mu.Lock()
					defer mu.Unlock()
					seen[call], _ = obstestkit.SpanIDsOf(ctx)
				}
				h.onHandle = func(ctx context.Context, m bw.Message) { note(ctx, "handle:"+m.ID) }
				h.onExtend = func(ctx context.Context, m bw.Message) error {
					note(ctx, "extend:"+m.ID)
					return nil
				}
				h.onSettle = note
				h.start(context.Background())
				defer h.close()
				h.receive(a, b)
				after(15 * time.Second)
				h.finish("a", nil)
				h.finish("b", nil)

				assert.Equal(t, map[string]string{
					"extend:a": traceA, "handle:a": traceA, "ack:a": traceA,
					"extend:b": traceB, "handle:b": traceB, "ack:b": traceB,
				}, seen)
			})
		})
	})
}

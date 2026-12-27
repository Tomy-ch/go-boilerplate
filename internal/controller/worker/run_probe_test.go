package worker

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	bw "go-boilerplate/internal/usecase/boundary/worker"
	mock_worker "go-boilerplate/internal/usecase/boundary/worker/mock"
	"go-boilerplate/pkg/xerrors"
)

const (
	probeTestBatch = 4
	probeTestProbe = 2
)

type probeTestReceive struct {
	msgs []bw.Message
	err  error
}

// probeTest は、受信と処理の結果を 1 つずつ進めながら poll を動かします。synctest の bubble の中で使います。
type probeTest struct {
	r       *run
	limits  []int // Receive に渡された上限。呼ばれた順
	feed    chan probeTestReceive
	results map[string]chan error
	started chan string // 処理が始まった ID。始まった順
	cancel  context.CancelFunc
	done    chan struct{} // poll が戻ると閉じる
}

// newProbeTestWorker は、ids のメッセージを扱う worker と、1 回の失敗で Open になる設定を用意します。
func newProbeTestWorker(t *testing.T, ids ...string) (*probeTest, Settings, testWorker) {
	t.Helper()
	h := &probeTest{
		feed:    make(chan probeTestReceive),
		results: map[string]chan error{},
		started: make(chan string, len(ids)+1),
		done:    make(chan struct{}),
	}
	for _, id := range append(ids, "trip") {
		h.results[id] = make(chan error, 1)
	}

	mc := mock_worker.NewMockConsumer(gomock.NewController(t))
	mc.EXPECT().Receive(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(func(ctx context.Context, limit int) ([]bw.Message, error) {
		h.limits = append(h.limits, limit)
		select {
		case got := <-h.feed:
			return got.msgs, got.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	mc.EXPECT().Ack(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	mc.EXPECT().NackWithBackoff(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	set := Settings{
		Concurrency: 8, MaxInFlight: 8, BatchSize: probeTestBatch, CircuitHalfOpenProbe: probeTestProbe,
		CircuitFailureThreshold: 1, CircuitOpenBackoffInitial: 10 * time.Second, CircuitOpenBackoffMax: time.Minute,
	}
	w := testWorker{name: "w", cons: mc, handler: handlerFunc(func(_ context.Context, m bw.Message) error {
		h.started <- m.ID
		return <-h.results[m.ID]
	})}
	return h, set, w
}

// newProbeTest は、ids のメッセージを扱う poll を、1 回の失敗で Open になる設定で始めます。
func newProbeTest(t *testing.T, ids ...string) *probeTest {
	t.Helper()
	h, set, w := newProbeTestWorker(t, ids...)
	h.r = newRun(newTestEngine(t, set, w), w)
	h.start(func(ctx context.Context) { h.r.poll(ctx, ctx) })
	h.r.cancel = h.cancel
	return h
}

// start は、loop を別 goroutine で始め、最初の Receive まで進めます。
func (h *probeTest) start(loop func(context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() {
		defer close(h.done)
		loop(ctx)
	}()
	synctest.Wait()
}

// stop は、start で始めた loop と処理中のものをすべて終わらせます。
func (h *probeTest) stop() {
	h.cancel()
	for _, result := range h.results {
		close(result)
	}
	<-h.done
	synctest.Wait()
}

// receive は、待っている Receive に msgs を渡し、次に待つ所まで進めます。
func (h *probeTest) receive(msgs ...bw.Message) {
	h.feed <- probeTestReceive{msgs: msgs}
	synctest.Wait()
}

// finish は、処理中の id を err で終わらせ、次に待つ所まで進めます。
func (h *probeTest) finish(id string, err error) {
	h.results[id] <- err
	synctest.Wait()
}

// halfOpen は、older を処理中のまま Open にし、cooldown の後の試行の Receive まで進めます。
// late は、Open になる前に始まっていた Receive に、Open の間に届くものです。
func (h *probeTest) halfOpen(t *testing.T, older, late []bw.Message) {
	t.Helper()
	h.receive(append(older, bw.Message{ID: "trip"})...)
	h.finish("trip", apperror.ErrRetryable)
	h.receive(late...)
	require.Equal(t, phaseOpen, h.r.cb.phaseNow())
	h.waitCooldown(t)
}

// waitCooldown は、cooldown が終わるまで Receive が無いことを確かめ、次の試行の Receive まで進めます。
func (h *probeTest) waitCooldown(t *testing.T) {
	t.Helper()
	received := len(h.limits)
	time.Sleep(h.r.cb.cooldown() - time.Millisecond)
	synctest.Wait()
	require.Len(t, h.limits, received)
	time.Sleep(2 * time.Millisecond)
	synctest.Wait()
	require.Len(t, h.limits, received+1)
	require.Equal(t, probeTestProbe, h.limits[received])
	require.Equal(t, phaseHalfOpen, h.r.cb.phaseNow())
}

// assertProbing は、試行の結果待ちで、次の Receive をしていないことを確かめます。
func (h *probeTest) assertProbing(t *testing.T, received int) {
	t.Helper()
	assert.Equal(t, phaseHalfOpen, h.r.cb.phaseNow())
	assert.Len(t, h.limits, received)
}

// assertRecovered は、Closed に戻り、通常の上限で次の Receive をしていることを確かめます。
func (h *probeTest) assertRecovered(t *testing.T, received int) {
	t.Helper()
	assert.Equal(t, phaseClosed, h.r.cb.phaseNow())
	require.Len(t, h.limits, received+1)
	assert.Equal(t, probeTestBatch, h.limits[received])
}

func assertPollIgnoresOlder(t *testing.T, result error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "older", "late", "p1", "p2")
		defer h.stop()
		h.halfOpen(t, []bw.Message{{ID: "older"}}, []bw.Message{{ID: "late"}})
		h.receive(bw.Message{ID: "p1"}, bw.Message{ID: "p2"})
		received := len(h.limits)

		h.finish("older", result)
		h.assertProbing(t, received)
		h.finish("late", result)
		h.assertProbing(t, received)
		h.finish("p1", nil)
		h.assertProbing(t, received)

		h.finish("p2", nil)
		h.assertRecovered(t, received)
	})
}

func runPollIgnoresOlderSuccess(t *testing.T) {
	t.Parallel()
	assertPollIgnoresOlder(t, nil)
}

func runPollIgnoresOlderFailure(t *testing.T) {
	t.Parallel()
	assertPollIgnoresOlder(t, apperror.ErrRetryable)
}

func runPollReopensOnProbeFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1", "p2")
		defer h.stop()
		h.halfOpen(t, nil, nil)
		h.receive(bw.Message{ID: "p1"}, bw.Message{ID: "p2"})

		h.finish("p1", apperror.ErrRetryable)
		assert.Equal(t, phaseOpen, h.r.cb.phaseNow())
		assert.Equal(t, 20*time.Second, h.r.cb.cooldown())

		h.finish("p2", apperror.ErrRetryable)
		assert.Equal(t, 20*time.Second, h.r.cb.cooldown())
		h.waitCooldown(t)
	})
}

// assertPollReopens は、試行の 2 件を first、second の順に終わらせ、1 件目の後が afterFirst、2 件目の後が Open になることを確かめます。
func assertPollReopens(t *testing.T, first, second error, afterFirst circuitPhase) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1", "p2")
		defer h.stop()
		h.halfOpen(t, nil, nil)
		h.receive(bw.Message{ID: "p1"}, bw.Message{ID: "p2"})

		h.finish("p1", first)
		assert.Equal(t, afterFirst, h.r.cb.phaseNow())
		h.finish("p2", second)

		assert.Equal(t, phaseOpen, h.r.cb.phaseNow())
		assert.Equal(t, 20*time.Second, h.r.cb.cooldown())
		h.waitCooldown(t)
	})
}

func runPollReopensAfterProbeSuccess(t *testing.T) {
	t.Parallel()
	assertPollReopens(t, nil, apperror.ErrRetryable, phaseHalfOpen)
}

func runPollStaysOpenAfterProbeFailure(t *testing.T) {
	t.Parallel()
	assertPollReopens(t, apperror.ErrRetryable, nil, phaseOpen)
}

// recoverAfterFailedProbe は、失敗した試行の p2 を処理中のまま残し、次の試行の成功で復旧させます。
func (h *probeTest) recoverAfterFailedProbe(t *testing.T) {
	t.Helper()
	h.halfOpen(t, nil, nil)
	h.receive(bw.Message{ID: "p1"}, bw.Message{ID: "p2"})
	h.finish("p1", apperror.ErrRetryable)
	h.waitCooldown(t)
	h.receive(bw.Message{ID: "next"})
	received := len(h.limits)
	h.finish("next", nil)
	h.assertRecovered(t, received)
}

// failAround は、閾値を 2 に上げてから、通常の受信の失敗 2 件の間に id を成功させます。
func (h *probeTest) failAround(t *testing.T, id string) {
	t.Helper()
	h.r.cb.mu.Lock()
	h.r.cb.threshold = 2
	h.r.cb.mu.Unlock()
	h.receive(bw.Message{ID: "f1"}, bw.Message{ID: "f2"})
	h.finish("f1", apperror.ErrRetryable)
	assert.Equal(t, phaseClosed, h.r.cb.phaseNow())
	h.finish(id, nil)
	assert.Equal(t, phaseClosed, h.r.cb.phaseNow())
	h.finish("f2", apperror.ErrRetryable)
}

func runPollIgnoresFinishedBatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1", "p2", "next")
		defer h.stop()
		h.recoverAfterFailedProbe(t)

		h.finish("p2", apperror.ErrRetryable)

		assert.Equal(t, phaseClosed, h.r.cb.phaseNow())
	})
}

func runPollIgnoresFinishedBatchSuccess(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1", "p2", "next", "f1", "f2")
		defer h.stop()
		h.recoverAfterFailedProbe(t)

		h.failAround(t, "p2")

		assert.Equal(t, phaseOpen, h.r.cb.phaseNow())
	})
}

func runPollCountsOlderSuccessAfterRecovery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "older", "p1", "f1", "f2")
		defer h.stop()
		h.halfOpen(t, []bw.Message{{ID: "older"}}, nil)
		h.receive(bw.Message{ID: "p1"})
		received := len(h.limits)
		h.finish("p1", nil)
		h.assertRecovered(t, received)

		h.failAround(t, "older")

		assert.Equal(t, phaseClosed, h.r.cb.phaseNow())
	})
}

func runPollCountsOlderFailureAfterRecovery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "older", "p1")
		defer h.stop()
		h.halfOpen(t, []bw.Message{{ID: "older"}}, nil)
		h.receive(bw.Message{ID: "p1"})
		received := len(h.limits)
		h.finish("p1", nil)
		h.assertRecovered(t, received)

		h.finish("older", apperror.ErrRetryable)

		assert.Equal(t, phaseOpen, h.r.cb.phaseNow())
	})
}

func runPollCountsProbeBeforeDispatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1", "p2")
		defer h.stop()
		h.halfOpen(t, nil, nil)
		// 空きを 1 件分だけ残し、p1 を渡した後の p2 を枠待ちにする。
		filled := cap(h.r.inflight) - 1
		for range filled {
			h.r.inflight <- struct{}{}
		}
		h.receive(bw.Message{ID: "p1"}, bw.Message{ID: "p2"})
		received := len(h.limits)

		h.finish("p1", nil)
		h.assertProbing(t, received)

		for range filled {
			<-h.r.inflight
		}
		h.finish("p2", nil)
		h.assertRecovered(t, received)
	})
}

func runPollRecoversFromPartialBatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1")
		defer h.stop()
		h.halfOpen(t, nil, nil)
		h.receive(bw.Message{ID: "p1"})
		received := len(h.limits)

		h.finish("p1", nil)

		h.assertRecovered(t, received)
	})
}

func runPollReopensOnProbeReceiveError(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t)
		defer h.stop()
		h.halfOpen(t, nil, nil)

		h.feed <- probeTestReceive{err: xerrors.New("broker unreachable")}
		synctest.Wait()

		assert.Equal(t, phaseOpen, h.r.cb.phaseNow())
		assert.Equal(t, 20*time.Second, h.r.cb.cooldown())
		h.waitCooldown(t)
	})
}

func runPollSameKeyProbe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "older", "p1")
		defer h.stop()
		h.halfOpen(t, []bw.Message{{ID: "older", PartitionKey: "k"}}, nil)
		h.receive(bw.Message{ID: "p1", PartitionKey: "k"})
		received := len(h.limits)

		h.finish("older", nil)
		h.assertProbing(t, received)

		h.finish("p1", nil)
		h.assertRecovered(t, received)
	})
}

func runPollStopsWhileProbing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1")
		defer h.stop()
		h.halfOpen(t, nil, nil)
		h.receive(bw.Message{ID: "p1"})

		h.cancel()
		<-h.done

		assert.Len(t, h.r.inflight, 1)
	})
}

func runPollStopsOnProbeFatal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newProbeTest(t, "p1", "p2")
		defer h.stop()
		h.halfOpen(t, nil, nil)
		h.receive(bw.Message{ID: "p1"}, bw.Message{ID: "p2"})

		h.finish("p1", apperror.ErrFatal)
		<-h.done

		require.ErrorIs(t, h.r.fatalErr(), apperror.ErrFatal)
		assert.Len(t, h.r.inflight, 1)
	})
}

func engineRunProbeDecidesRecovery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, set, w := newProbeTestWorker(t, "older", "probe")
		eng := newTestEngine(t, set, w)
		var err error
		h.start(func(ctx context.Context) { err = eng.Run(ctx, w.Name()) })
		defer func() {
			h.stop()
			require.NoError(t, err)
		}()

		h.receive(bw.Message{ID: "older", PartitionKey: "k"}, bw.Message{ID: "trip"})
		require.Len(t, h.started, 2)
		assert.ElementsMatch(t, []string{"older", "trip"}, []string{<-h.started, <-h.started})
		h.finish("trip", apperror.ErrRetryable)
		h.receive()
		require.Equal(t, []int{probeTestBatch, probeTestBatch}, h.limits)

		time.Sleep(set.CircuitOpenBackoffInitial)
		synctest.Wait()
		require.Equal(t, []int{probeTestBatch, probeTestBatch, probeTestProbe}, h.limits)
		h.receive(bw.Message{ID: "probe", PartitionKey: "k"})
		assert.Empty(t, h.started)

		h.finish("older", nil)
		require.Len(t, h.started, 1)
		assert.Equal(t, "probe", <-h.started)
		assert.Len(t, h.limits, 3)

		h.finish("probe", nil)
		assert.Equal(t, []int{probeTestBatch, probeTestBatch, probeTestProbe, probeTestBatch}, h.limits)
	})
}

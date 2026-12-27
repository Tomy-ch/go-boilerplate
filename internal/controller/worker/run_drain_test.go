package worker

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	bw "go-boilerplate/internal/usecase/boundary/worker"
	mock_worker "go-boilerplate/internal/usecase/boundary/worker/mock"
)

// drainTest は、処理の結果を 1 つずつ進めながら loop を動かし、確定と延長の呼び出しを記録します。synctest の bubble の中で使います。
type drainTest struct {
	r         *run
	feed      chan []bw.Message
	gate      chan struct{} // nil でなければ、キャンセルされた Receive は、閉じるまで戻らない
	late      []bw.Message  // キャンセルされた Receive が、エラーの代わりに返すもの
	onHandle  func(ctx context.Context, m bw.Message)
	onExtend  func(ctx context.Context, m bw.Message) error // nil なら成功する
	onFail    func() error                                  // nil なら成功する
	onSettle  func(ctx context.Context, call string)
	lease     time.Duration // 受信した時の可視性。0 なら追わない
	ignoreCtx bool          // 処理が context のキャンセルに応じない
	results   map[string]chan error
	released  chan struct{} // close で閉じる。途中で失敗しても、待っている mock を残さない

	mu      sync.Mutex
	started []string // 処理が始まった ID。始まった順
	calls   []string // 確定の呼び出し（"ack:ID" など）。呼ばれた順。キャンセル済みの context なら "canceled:" が付く
	begin   time.Time
	extends map[string][]time.Duration // ID ごとの、Extend を呼んだ時刻（begin からの経過）
	leases  map[string]time.Time       // ID ごとの、可視性が切れる時刻
	lapsed  []string                   // 可視性が切れた後に呼ばれた、延長と確定

	cancel context.CancelFunc
	done   chan error
	wait   func() error // loop の戻り値を待つ
}

func newDrainTest(t *testing.T, edit func(*Settings), ids ...string) *drainTest {
	t.Helper()
	h := &drainTest{
		feed: make(chan []bw.Message), results: map[string]chan error{}, done: make(chan error, 1),
		extends: map[string][]time.Duration{}, leases: map[string]time.Time{}, released: make(chan struct{}),
	}
	h.wait = sync.OnceValue(func() error { return <-h.done })
	for _, id := range ids {
		h.results[id] = make(chan error, 1)
	}

	ctrl := gomock.NewController(t)
	mc, fh := mock_worker.NewMockConsumer(ctrl), mock_worker.NewMockFailureHandler(ctrl)
	mc.EXPECT().Receive(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(h.receiveNext)
	mc.EXPECT().Ack(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, m bw.Message) error { return h.record(ctx, "ack", m) },
	)
	mc.EXPECT().Nack(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, m bw.Message) error { return h.record(ctx, "nack", m) },
	)
	mc.EXPECT().NackWithBackoff(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, m bw.Message, _ time.Duration) error { return h.record(ctx, "backoff", m) },
	)
	mc.EXPECT().Extend(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(h.extend)
	fh.EXPECT().Fail(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, m bw.Message, _ error) error {
			if err := h.record(ctx, "fail", m); err != nil || h.onFail == nil {
				return err
			}
			return h.onFail()
		},
	)

	set := Settings{Concurrency: 4, MaxInFlight: 8, BatchSize: 8, DrainTimeout: 10 * time.Second}
	edit(&set)
	w := testWorker{name: "w", cons: mc, failure: fh, handler: handlerFunc(h.handle)}
	h.r = newRun(newTestEngine(t, set, w), w)
	return h
}

func defaultDrainSettings(*Settings) {}

// singleSlot は、同時に 1 件だけ処理する設定にします。
func singleSlot(set *Settings) { set.Concurrency = 1 }

func (h *drainTest) receiveNext(ctx context.Context, _ int) ([]bw.Message, error) {
	select {
	case msgs := <-h.feed:
		return msgs, nil
	case <-ctx.Done():
	}
	if h.gate != nil {
		select {
		case <-h.gate:
		case <-h.released:
		}
	}
	if h.late != nil {
		return h.late, nil
	}
	return nil, ctx.Err()
}

func (h *drainTest) handle(ctx context.Context, m bw.Message) error {
	h.mu.Lock()
	h.started = append(h.started, m.ID)
	h.mu.Unlock()
	if h.onHandle != nil {
		h.onHandle(ctx, m)
	}
	if h.ignoreCtx {
		return <-h.results[m.ID]
	}
	select {
	case err := <-h.results[m.ID]:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *drainTest) extend(ctx context.Context, m bw.Message, d time.Duration) error {
	h.mu.Lock()
	h.extends[m.ID] = append(h.extends[m.ID], time.Since(h.begin))
	h.checkLease("extend:"+m.ID, m)
	h.leases[m.ID] = time.Now().Add(d)
	h.mu.Unlock()
	if h.onExtend == nil {
		return nil
	}
	return h.onExtend(ctx, m)
}

// record は、確定の呼び出しを残してから onSettle を呼びます。receipt handle を持つ配送なら "ack:ID@handle" の形にします。
func (h *drainTest) record(ctx context.Context, kind string, m bw.Message) error {
	call := kind + ":" + m.ID
	if handle, ok := m.Attributes[bw.AttrReceiptHandle]; ok {
		call += "@" + handle
	}
	if ctx.Err() != nil {
		call = "canceled:" + call
	}
	h.mu.Lock()
	h.calls = append(h.calls, call)
	h.checkLease(call, m)
	h.mu.Unlock()
	if h.onSettle != nil {
		h.onSettle(ctx, call)
	}
	return ctx.Err()
}

// checkLease は、可視性が切れた後の呼び出しを残します。mu を持って呼びます。
func (h *drainTest) checkLease(call string, m bw.Message) {
	if h.lease > 0 && !time.Now().Before(h.leases[m.ID]) {
		h.lapsed = append(h.lapsed, call)
	}
}

// start は、loop を別 goroutine で始め、最初の Receive まで進めます。
func (h *drainTest) start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	h.cancel = cancel
	h.begin = time.Now()
	go func() { h.done <- h.r.loop(ctx) }()
	synctest.Wait()
}

// close は、loop を止めて、処理中のものがすべて終わるまで進めます。
func (h *drainTest) close() {
	h.cancel()
	close(h.released)
	_ = h.wait()
	for _, result := range h.results {
		close(result)
	}
	synctest.Wait()
}

// receive は、待っている Receive に msgs を渡し、次に待つ所まで進めます。
func (h *drainTest) receive(msgs ...bw.Message) {
	h.mu.Lock()
	for _, m := range msgs {
		h.leases[m.ID] = time.Now().Add(h.lease)
	}
	h.mu.Unlock()
	h.feed <- msgs
	synctest.Wait()
}

// stop は、停止の合図を出し、次に待つ所まで進めます。
func (h *drainTest) stop() {
	h.cancel()
	synctest.Wait()
}

// finish は、処理中の id を err で終わらせ、次に待つ所まで進めます。
func (h *drainTest) finish(id string, err error) {
	h.results[id] <- err
	synctest.Wait()
}

func (h *drainTest) startedIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.started)
}

// extendedAt は、id の Extend を呼んだ時刻を、start からの経過で返します。
func (h *drainTest) extendedAt(id string) []time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.extends[id])
}

func (h *drainTest) settled() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls)
}

func runLoopHandleContextLivesUntilDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		type ctxKey struct{}
		h := newDrainTest(t, defaultDrainSettings, "a")
		handled := make(chan context.Context, 1)
		h.onHandle = func(ctx context.Context, _ bw.Message) { handled <- ctx }
		parent, cancelParent := context.WithTimeout(context.WithValue(context.Background(), ctxKey{}, "value"), time.Minute)
		defer cancelParent()
		h.start(parent)
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		require.Len(t, handled, 1)
		handling := <-handled
		assert.Equal(t, "value", handling.Value(ctxKey{}))
		_, hasDeadline := handling.Deadline()
		assert.False(t, hasDeadline)

		h.stop()
		time.Sleep(h.r.e.set.DrainTimeout - time.Millisecond)
		synctest.Wait()
		require.NoError(t, handling.Err())

		time.Sleep(time.Millisecond)
		require.NoError(t, h.wait())
		synctest.Wait()
		require.ErrorIs(t, handling.Err(), context.Canceled)
		assert.Empty(t, h.settled())
	})
}

func runLoopCountsDeadlineFromIntakeEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, defaultDrainSettings, "a")
		h.gate = make(chan struct{})
		handled := make(chan context.Context, 1)
		h.onHandle = func(ctx context.Context, _ bw.Message) { handled <- ctx }
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		require.Len(t, handled, 1)
		handling := <-handled

		h.stop()
		time.Sleep(h.r.e.set.DrainTimeout / 2)
		close(h.gate)
		synctest.Wait()
		time.Sleep(h.r.e.set.DrainTimeout - time.Millisecond)
		synctest.Wait()
		require.NoError(t, handling.Err())

		time.Sleep(time.Millisecond)
		synctest.Wait()
		require.ErrorIs(t, handling.Err(), context.Canceled)
	})
}

func runLoopSettlesWhileDraining(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, defaultDrainSettings, "ok", "retry", "bad")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "ok"}, bw.Message{ID: "retry"}, bw.Message{ID: "bad"})
		h.stop()
		stopped := time.Now()

		h.finish("ok", nil)
		h.finish("retry", apperror.ErrRetryable)
		h.finish("bad", apperror.ErrPermanent)

		require.NoError(t, h.wait())
		assert.Equal(t, []string{"ack:ok", "backoff:retry", "fail:bad", "ack:bad"}, h.settled())
		assert.Zero(t, time.Since(stopped))
	})
}

func runLoopReturnsMessageWaitingForSlot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, singleSlot, "a", "b")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		h.receive(bw.Message{ID: "b"})

		h.stop()
		assert.Equal(t, []string{"nack:b"}, h.settled())

		h.finish("a", nil)
		require.NoError(t, h.wait())
		assert.Equal(t, []string{"nack:b", "ack:a"}, h.settled())
		assert.Equal(t, []string{"a"}, h.startedIDs())
	})
}

func runLoopReturnsSameKeyAfterEarlierSettles(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, defaultDrainSettings, "a", "b")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", PartitionKey: "k"}, bw.Message{ID: "b", PartitionKey: "k"})

		h.stop()
		assert.Empty(t, h.settled())

		h.finish("a", apperror.ErrRetryable)
		require.NoError(t, h.wait())
		assert.Equal(t, []string{"backoff:a", "nack:b"}, h.settled())
		assert.Equal(t, []string{"a"}, h.startedIDs())
	})
}

func runLoopReturnsSameKeyAfterEarlierResponds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, defaultDrainSettings, "a", "b")
		respond := make(chan struct{})
		h.onSettle = func(_ context.Context, call string) {
			if call == "backoff:a" {
				<-respond
			}
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", PartitionKey: "k"}, bw.Message{ID: "b", PartitionKey: "k"})

		h.stop()
		h.finish("a", apperror.ErrRetryable)
		settledBeforeResponse := h.settled()
		close(respond)
		require.NoError(t, h.wait())

		assert.Equal(t, []string{"backoff:a"}, settledBeforeResponse)
		assert.Equal(t, []string{"backoff:a", "nack:b"}, h.settled())
	})
}

func runLoopSettlesEachDeliveryOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, singleSlot, "a")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", Attributes: map[string]string{bw.AttrReceiptHandle: "1"}})
		h.receive(bw.Message{ID: "a", Attributes: map[string]string{bw.AttrReceiptHandle: "2"}})

		h.stop()
		h.finish("a", apperror.ErrRetryable)
		require.NoError(t, h.wait())

		assert.Equal(t, []string{"nack:a@2", "backoff:a@1"}, h.settled())
	})
}

func runLoopCancelsSettlingAtDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) { set.Concurrency = 3 }, "ok", "retry", "bad", "waiting")
		var mu sync.Mutex
		canceledAt := map[string]time.Duration{}
		var stopped time.Time
		h.onSettle = func(ctx context.Context, call string) {
			select {
			case <-ctx.Done():
			case <-h.released:
				return
			}
			mu.Lock()
			defer mu.Unlock()
			canceledAt[call] = time.Since(stopped)
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "ok"}, bw.Message{ID: "retry"}, bw.Message{ID: "bad"})
		h.receive(bw.Message{ID: "waiting"})

		stopped = time.Now()
		h.stop()
		h.finish("ok", nil)
		h.finish("retry", apperror.ErrRetryable)
		h.finish("bad", apperror.ErrPermanent)
		require.NoError(t, h.wait())
		synctest.Wait()

		deadline := h.r.e.set.DrainTimeout
		assert.Equal(t, map[string]time.Duration{
			"ack:ok": deadline, "backoff:retry": deadline, "fail:bad": deadline, "nack:waiting": deadline,
		}, canceledAt)
		assert.Len(t, h.settled(), 4)
	})
}

func runLoopLeavesSameKeyAfterDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, defaultDrainSettings, "a", "b")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a", PartitionKey: "k"}, bw.Message{ID: "b", PartitionKey: "k"})

		h.stop()
		require.NoError(t, h.wait())
		synctest.Wait()

		assert.Empty(t, h.settled())
		assert.Equal(t, []string{"a"}, h.startedIDs())
		assert.Empty(t, h.r.inflight)
	})
}

func runLoopReturnsUnstartedAfterReceiveEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, singleSlot, "a", "b", "late")
		h.gate = make(chan struct{})
		h.late = []bw.Message{{ID: "late"}}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		h.receive(bw.Message{ID: "b"})

		h.stop()
		settledBeforeReceiveEnds := h.settled()
		close(h.gate)
		synctest.Wait()

		assert.Empty(t, settledBeforeReceiveEnds)
		assert.ElementsMatch(t, []string{"nack:b", "nack:late"}, h.settled())
		assert.Equal(t, []string{"a"}, h.startedIDs())
	})
}

func runLoopFatalLetsOthersFinish(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) { set.Concurrency = 2 }, "fatal", "other", "waiting")
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "fatal"}, bw.Message{ID: "other"})
		h.receive(bw.Message{ID: "waiting"})

		h.finish("fatal", apperror.ErrFatal)
		assert.Equal(t, []string{"nack:waiting"}, h.settled())

		h.finish("other", nil)
		require.ErrorIs(t, h.wait(), apperror.ErrFatal)
		assert.Equal(t, []string{"nack:waiting", "ack:other"}, h.settled())
		assert.ElementsMatch(t, []string{"fatal", "other"}, h.startedIDs())
	})
}

func runLoopFatalStopsDespiteHungExtend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, func(set *Settings) { set.ExtendInterval = time.Second }, "a")
		h.onExtend = func(ctx context.Context, _ bw.Message) error {
			<-ctx.Done()
			return ctx.Err()
		}
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})
		time.Sleep(time.Second)
		synctest.Wait()

		h.finish("a", apperror.ErrFatal)
		failed := time.Now()

		require.ErrorIs(t, h.wait(), apperror.ErrFatal)
		assert.Equal(t, h.r.e.set.DrainTimeout, time.Since(failed))
	})
}

func runLoopRecordsFatalAfterDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newDrainTest(t, defaultDrainSettings, "a")
		h.ignoreCtx = true
		h.start(context.Background())
		defer h.close()
		h.receive(bw.Message{ID: "a"})

		h.stop()
		require.NoError(t, h.wait())
		h.finish("a", apperror.ErrFatal)

		require.ErrorIs(t, h.r.fatalErr(), apperror.ErrFatal)
		assert.Empty(t, h.settled())
	})
}

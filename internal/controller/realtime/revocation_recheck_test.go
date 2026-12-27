package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_ctrlrealtime "go-boilerplate/internal/controller/realtime/mock"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
)

// testRetryDelay は、照合に失敗してからやり直すまでの時間です。
const testRetryDelay = 5 * time.Second

// newRecheckForTest は、recheck と、その依存と、記録したログの件数を返す関数を作ります。
func newRecheckForTest(
	t *testing.T,
) (*revocationRecheck, *mock_ctrlrealtime.MockRevocationReconciler, *clocktestkit.StepClock, func() int) {
	t.Helper()

	reconciler := mock_ctrlrealtime.NewMockRevocationReconciler(gomock.NewController(t))
	clk := clocktestkit.NewStepClock(engineStart, time.Second)
	log, logs := logging.NewObservedTestLogger(t)

	return newRevocationRecheck(reconciler, clk, log, testRetryDelay), reconciler, clk, logs.Len
}

func pass(t *testing.T, clk *clocktestkit.StepClock, seconds int) {
	t.Helper()

	for range seconds {
		require.NoError(t, clk.Sleep(context.Background(), 0))
	}
}

func Test_newRevocationRecheck(t *testing.T) {
	t.Parallel()

	r, reconciler, clk, _ := newRecheckForTest(t)

	assert.Same(t, reconciler, r.reconciler)
	assert.Same(t, clk, r.clock)
	assert.NotNil(t, r.log)
	assert.Equal(t, testRetryDelay, r.retryDelay)
	assert.Zero(t, r.settleAt)
	assert.Zero(t, r.retryAt)
}

func Test_revocationRecheck_scheduleSettled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("予定を、いまから 90 秒後に置き直す", func(t *testing.T) {
			t.Parallel()

			r, _, clk, _ := newRecheckForTest(t)
			r.scheduleSettled()
			pass(t, clk, 30)

			r.scheduleSettled()

			assert.Equal(t, engineStart.Add(120*time.Second), r.settleAt)
		})
	})
}

func Test_revocationRecheck_start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象を取り直してから照合する", func(t *testing.T) {
			t.Parallel()

			r, reconciler, _, _ := newRecheckForTest(t)
			gomock.InOrder(
				reconciler.EXPECT().Begin(),
				reconciler.EXPECT().Reconcile(gomock.Any()).Return(nil),
			)

			r.start(t.Context())

			assert.Zero(t, r.retryAt)
		})
	})
}

func Test_revocationRecheck_runDue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("予定の時刻より前は照合しない", func(t *testing.T) {
			t.Parallel()

			r, _, clk, _ := newRecheckForTest(t)
			r.scheduleSettled()
			pass(t, clk, 89)

			r.runDue(t.Context())
		})

		t.Run("予定の時刻に 1 度だけ照合する", func(t *testing.T) {
			t.Parallel()

			r, reconciler, clk, _ := newRecheckForTest(t)
			r.scheduleSettled()
			pass(t, clk, 90)
			reconciler.EXPECT().Begin()
			reconciler.EXPECT().Reconcile(gomock.Any()).Return(nil)

			r.runDue(t.Context())
			r.runDue(t.Context())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した照合は、待ち時間の後に残りだけをやり直し、終われば止まる", func(t *testing.T) {
			t.Parallel()

			r, reconciler, clk, _ := newRecheckForTest(t)
			gomock.InOrder(
				reconciler.EXPECT().Begin(),
				reconciler.EXPECT().Reconcile(gomock.Any()).Return(apperror.ErrUnavailable),
				reconciler.EXPECT().Reconcile(gomock.Any()).Return(nil),
			)
			r.start(t.Context())

			pass(t, clk, 4)
			r.runDue(t.Context())
			pass(t, clk, 1)
			r.runDue(t.Context())
			pass(t, clk, 60)
			r.runDue(t.Context())
		})

		t.Run("やり直しが残っていても、予定の時刻には対象を取り直す", func(t *testing.T) {
			t.Parallel()

			r, reconciler, clk, _ := newRecheckForTest(t)
			r.scheduleSettled()
			gomock.InOrder(
				reconciler.EXPECT().Begin(),
				reconciler.EXPECT().Reconcile(gomock.Any()).Return(apperror.ErrUnavailable),
				reconciler.EXPECT().Begin(),
				reconciler.EXPECT().Reconcile(gomock.Any()).Return(nil),
			)
			r.start(t.Context())
			pass(t, clk, 90)

			r.runDue(t.Context())
			r.runDue(t.Context())
		})
	})
}

func Test_revocationRecheck_reconcile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("照合に 5 秒の期限を付ける", func(t *testing.T) {
			t.Parallel()

			r, reconciler, _, _ := newRecheckForTest(t)
			reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(ctx context.Context) error {
				deadline, ok := ctx.Deadline()
				assert.True(t, ok)
				assert.InDelta(t, 5*time.Second, time.Until(deadline), float64(time.Second))

				return nil
			})

			r.reconcile(t.Context())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗を記録し、やり直しを予定する", func(t *testing.T) {
			t.Parallel()

			r, reconciler, _, logCount := newRecheckForTest(t)
			reconciler.EXPECT().Reconcile(gomock.Any()).Return(apperror.ErrUnavailable)

			r.reconcile(t.Context())

			assert.Equal(t, 1, logCount())
			assert.Equal(t, engineStart.Add(testRetryDelay), r.retryAt)
		})

		t.Run("停止中の失敗は記録せず、やり直しも予定しない", func(t *testing.T) {
			t.Parallel()

			r, reconciler, _, logCount := newRecheckForTest(t)
			ctx, cancel := context.WithCancel(t.Context())
			reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(context.Context) error {
				cancel()

				return apperror.ErrCanceled
			})

			r.reconcile(ctx)

			assert.Zero(t, logCount())
			assert.Zero(t, r.retryAt)
		})
	})
}

func Test_isDue(t *testing.T) {
	t.Parallel()

	assert.False(t, isDue(time.Time{}, engineStart), "予定が無い")
	assert.False(t, isDue(engineStart.Add(time.Nanosecond), engineStart))
	assert.True(t, isDue(engineStart, engineStart))
}

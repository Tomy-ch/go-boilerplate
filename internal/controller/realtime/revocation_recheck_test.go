package realtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_ctrlrealtime "go-boilerplate/internal/controller/realtime/mock"
	"go-boilerplate/internal/logging"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
)

// testRetryDelay は、照合に失敗してからやり直すまでの時間です。
const testRetryDelay = 5 * time.Second

// checkRecord は、照合の呼び出しを、作ってからの経過時間つきで記録します。
type checkRecord struct {
	mu    sync.Mutex
	began time.Time
	calls []string
	// results は、照合が順に返す結果です。尽きたら成功を返します。
	results []error
	// during は、照合の途中で行うことです。
	during func(ctx context.Context)
}

// newCheckRecord は、reconciler の呼び出しをすべて受ける記録を作ります。
func newCheckRecord(reconciler *mock_ctrlrealtime.MockRevocationReconciler) *checkRecord {
	c := &checkRecord{began: time.Now()}
	reconciler.EXPECT().Begin().Do(func() { c.record("begin") }).AnyTimes()
	reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(ctx context.Context) error {
		c.record("reconcile")

		if c.during != nil {
			c.during(ctx)
		}

		return c.nextResult()
	}).AnyTimes()

	return c
}

func (c *checkRecord) record(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.calls = append(c.calls, name+"@"+time.Since(c.began).String())
}

func (c *checkRecord) nextResult() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.results) == 0 {
		return nil
	}

	err := c.results[0]
	c.results = c.results[1:]

	return err
}

func (c *checkRecord) list() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]string(nil), c.calls...)
}

func newRecheckForTest(t *testing.T) (*revocationRecheck, *mock_ctrlrealtime.MockRevocationReconciler, func() int) {
	t.Helper()

	reconciler := mock_ctrlrealtime.NewMockRevocationReconciler(gomock.NewController(t))
	log, logs := logging.NewObservedTestLogger(t)

	return newRevocationRecheck(reconciler, log, otelmetrics.NewNoopRealtimeMetrics(t), testRetryDelay), reconciler, logs.Len
}

// recordChecks は、r の計装を記録するものに替え、照合の回数の描画を返す関数を返します。1 回も数えていなければ空です。
func recordChecks(t *testing.T, r *revocationRecheck) func() string {
	t.Helper()

	rec := testkit.NewMetricRecorder(t)
	metrics, err := otelmetrics.NewRealtimeMetrics(rec.MeterProvider())
	require.NoError(t, err)
	r.metrics = metrics

	return func() string {
		head, points, counted := strings.Cut(rec.Render(t), "\n")
		if counted {
			assert.Contains(t, head, " realtime.revocation_check.executions ")
		}

		return points
	}
}

func Test_newRevocationRecheck(t *testing.T) {
	t.Parallel()

	r, reconciler, _ := newRecheckForTest(t)

	assert.Same(t, reconciler, r.reconciler)
	assert.NotNil(t, r.log)
	assert.NotNil(t, r.metrics)
	assert.Equal(t, testRetryDelay, r.retryDelay)
	assert.Equal(t, 1, cap(r.recreated))
}

func Test_revocationRecheck_receivingEndRecreated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取られる前に重ねて呼んでも待たず、合図は 1 つにまとまる", func(t *testing.T) {
			t.Parallel()

			r, _, _ := newRecheckForTest(t)

			r.receivingEndRecreated()
			r.receivingEndRecreated()

			assert.Len(t, r.recreated, 1)
		})
	})
}

func Test_revocationRecheck_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("始めてから 90 秒後に 1 度だけ照合する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				go r.run(t.Context())

				time.Sleep(time.Hour)

				assert.Equal(t, []string{"begin@1m30s", "reconcile@1m30s"}, checks.list())
			})
		})

		t.Run("作り直した直後に照合し、90 秒後の照合は作り直しから数え直す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				go r.run(t.Context())

				time.Sleep(time.Minute)
				r.receivingEndRecreated()
				time.Sleep(time.Hour)

				assert.Equal(t, []string{
					"begin@1m0s", "reconcile@1m0s", "begin@2m30s", "reconcile@2m30s",
				}, checks.list())
			})
		})

		t.Run("失敗した照合は 5 秒おきに残りだけをやり直し、終われば止まる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				checks.results = []error{apperror.ErrUnavailable, apperror.ErrUnavailable}
				r.receivingEndRecreated()
				go r.run(t.Context())

				time.Sleep(time.Minute)

				assert.Equal(t, []string{"begin@0s", "reconcile@0s", "reconcile@5s", "reconcile@10s"}, checks.list())
			})
		})

		t.Run("作り直しの直後もやり直しも 90 秒後も、照合 1 回につき 1 つだけ数える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				counted := recordChecks(t, r)
				checks := newCheckRecord(reconciler)
				checks.results = []error{apperror.ErrUnavailable, apperror.ErrUnavailable}
				r.receivingEndRecreated()
				go r.run(t.Context())

				time.Sleep(time.Second)
				assert.Equal(t, "  {result=STRING:\"error\"} value=1\n", counted())

				time.Sleep(5 * time.Second)
				assert.Equal(t, "  {result=STRING:\"error\"} value=2\n", counted())

				time.Sleep(5 * time.Second)
				assert.Equal(t, "  {result=STRING:\"error\"} value=2\n  {result=STRING:\"ok\"} value=1\n", counted())

				time.Sleep(time.Hour)
				assert.Equal(t, "  {result=STRING:\"error\"} value=2\n  {result=STRING:\"ok\"} value=2\n", counted())
				assert.Equal(t, []string{
					"begin@0s", "reconcile@0s", "reconcile@5s", "reconcile@10s", "begin@1m30s", "reconcile@1m30s",
				}, checks.list())
			})
		})

		t.Run("やり直すまでの時間は、照合が終わってから数える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				checks.results = []error{apperror.ErrUnavailable}
				checks.during = func(context.Context) { time.Sleep(20 * time.Second) }
				r.receivingEndRecreated()
				go r.run(t.Context())

				time.Sleep(time.Minute)

				assert.Equal(t, []string{"begin@0s", "reconcile@0s", "reconcile@25s"}, checks.list())
			})
		})

		t.Run("やり直しを待つ間にまた作り直したら、対象を取り直す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				checks.results = []error{apperror.ErrUnavailable}
				r.receivingEndRecreated()
				go r.run(t.Context())

				time.Sleep(3 * time.Second)
				r.receivingEndRecreated()
				time.Sleep(time.Minute)

				assert.Equal(t, []string{"begin@0s", "reconcile@0s", "begin@3s", "reconcile@3s"}, checks.list())
			})
		})

		t.Run("照合の途中で作り直したら、終わった後に対象を取り直す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				checks.during = func(context.Context) { time.Sleep(4 * time.Second) }
				r.receivingEndRecreated()
				go r.run(t.Context())

				time.Sleep(time.Second)
				r.receivingEndRecreated()
				time.Sleep(time.Minute)

				assert.Equal(t, []string{"begin@0s", "reconcile@0s", "begin@4s", "reconcile@4s"}, checks.list())
			})
		})

		t.Run("照合の途中で 90 秒の予定と作り直しが重なったら、作り直しの照合だけを行う", func(t *testing.T) {
			t.Parallel()

			// 重なった 2 つのどちらが先に選ばれるかは select の無作為な選択で決まるので、両方を通るまで繰り返す。
			for range 20 {
				synctest.Test(t, func(t *testing.T) {
					r, reconciler, _ := newRecheckForTest(t)
					checks := newCheckRecord(reconciler)
					checks.during = func(context.Context) {
						checks.during = nil
						time.Sleep(100 * time.Second)
					}
					r.receivingEndRecreated()
					go r.run(t.Context())

					time.Sleep(95 * time.Second)
					r.receivingEndRecreated()
					time.Sleep(time.Hour)

					assert.Equal(t, []string{
						"begin@0s", "reconcile@0s", "begin@1m40s", "reconcile@1m40s", "begin@3m10s", "reconcile@3m10s",
					}, checks.list())
				})
			}
		})

		t.Run("照合の途中でも、停止すれば返る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, logCount := newRecheckForTest(t)
				checks := newCheckRecord(reconciler)
				checks.results = []error{apperror.ErrCanceled}
				checks.during = func(ctx context.Context) { <-ctx.Done() }
				r.receivingEndRecreated()
				ctx, cancel := context.WithCancel(t.Context())
				began := time.Now()
				time.AfterFunc(time.Second, cancel)

				r.run(ctx)

				assert.Equal(t, time.Second, time.Since(began))
				assert.Zero(t, logCount())
			})
		})
	})
}

func Test_revocationRecheck_reconcile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("30 秒の期限を付けて照合し、終わったことを返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(ctx context.Context) error {
					deadline, ok := ctx.Deadline()
					assert.True(t, ok)
					assert.Equal(t, 30*time.Second, time.Until(deadline))

					return nil
				})

				assert.True(t, r.reconcile(t.Context()))
			})
		})

		t.Run("終わった照合を成功として数える", func(t *testing.T) {
			t.Parallel()

			r, reconciler, _ := newRecheckForTest(t)
			counted := recordChecks(t, r)
			reconciler.EXPECT().Reconcile(gomock.Any()).Return(nil)

			assert.True(t, r.reconcile(t.Context()))
			assert.Equal(t, "  {result=STRING:\"ok\"} value=1\n", counted())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗を記録し、残りがあることを返す", func(t *testing.T) {
			t.Parallel()

			r, reconciler, logCount := newRecheckForTest(t)
			counted := recordChecks(t, r)
			reconciler.EXPECT().Reconcile(gomock.Any()).Return(apperror.ErrUnavailable)

			assert.False(t, r.reconcile(t.Context()))
			assert.Equal(t, 1, logCount())
			assert.Equal(t, "  {result=STRING:\"error\"} value=1\n", counted())
		})

		t.Run("30 秒の期限切れを失敗として数える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, _ := newRecheckForTest(t)
				counted := recordChecks(t, r)
				reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(ctx context.Context) error {
					<-ctx.Done()

					return ctx.Err()
				})

				assert.False(t, r.reconcile(t.Context()))
				assert.Equal(t, "  {result=STRING:\"error\"} value=1\n", counted())
			})
		})

		t.Run("停止中の失敗は記録しない", func(t *testing.T) {
			t.Parallel()

			r, reconciler, logCount := newRecheckForTest(t)
			counted := recordChecks(t, r)
			ctx, cancel := context.WithCancel(t.Context())
			reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(context.Context) error {
				cancel()

				return apperror.ErrCanceled
			})

			assert.False(t, r.reconcile(ctx))
			assert.Zero(t, logCount())
			assert.Empty(t, counted())
		})

		t.Run("期限切れと停止が重なった失敗は記録しない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				r, reconciler, logCount := newRecheckForTest(t)
				counted := recordChecks(t, r)
				ctx, cancel := context.WithCancel(t.Context())
				reconciler.EXPECT().Reconcile(gomock.Any()).DoAndReturn(func(checkCtx context.Context) error {
					<-checkCtx.Done()
					cancel()

					return checkCtx.Err()
				})

				assert.False(t, r.reconcile(ctx))
				assert.Zero(t, logCount())
				assert.Empty(t, counted())
			})
		})
	})
}

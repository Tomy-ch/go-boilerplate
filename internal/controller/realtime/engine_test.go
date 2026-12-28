package realtime

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_ctrlrealtime "go-boilerplate/internal/controller/realtime/mock"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
	"go-boilerplate/pkg/xerrors"
)

// sinkRecord は、mock の受け口が受けた呼び出しの記録です。
type sinkRecord struct {
	mu          sync.Mutex
	wakeups     map[rt.StreamID][]rt.Sequence
	revocations []rt.Revocation
}

// engineMocks は、engine の依存の mock と、受け口の記録、観測したログを数える関数です。
type engineMocks struct {
	sub           *mock_realtime.MockInstanceSubscription
	reprovisioner *mock_ctrlrealtime.MockReprovisioner
	fanout        *mock_ctrlrealtime.MockFanoutObserver
	sleeper       *mock_clock.MockSleeper
	waker         *mock_ctrlrealtime.MockWaker
	revoker       *mock_ctrlrealtime.MockRevoker
	reconciler    *mock_ctrlrealtime.MockRevocationReconciler
	checks        *checkRecord
	sinks         *sinkRecord
	// logCount は、msg のログの件数を返します（msg が空なら全件）。
	logCount func(msg string) int
}

func newEngine(t *testing.T, set Settings) (*Engine, engineMocks) {
	t.Helper()

	ctrl := gomock.NewController(t)
	m := engineMocks{
		sub:           mock_realtime.NewMockInstanceSubscription(ctrl),
		reprovisioner: mock_ctrlrealtime.NewMockReprovisioner(ctrl),
		fanout:        mock_ctrlrealtime.NewMockFanoutObserver(ctrl),
		sleeper:       mock_clock.NewMockSleeper(ctrl),
		waker:         mock_ctrlrealtime.NewMockWaker(ctrl),
		revoker:       mock_ctrlrealtime.NewMockRevoker(ctrl),
		reconciler:    mock_ctrlrealtime.NewMockRevocationReconciler(ctrl),
		sinks:         &sinkRecord{wakeups: map[rt.StreamID][]rt.Sequence{}},
	}
	m.checks = newCheckRecord(m.reconciler)
	// 既定では作り直しを呼ばせない。AnyTimes で吸収すると、Run から repairIfGone の呼び出しを
	// 削除する変更が全テスト緑のまま通ってしまう。呼ばれる想定のテストが個別に EXPECT を置く。
	m.waker.EXPECT().Wake(gomock.Any(), gomock.Any(), gomock.Any()).
		Do(func(_ context.Context, streamID rt.StreamID, upTo rt.Sequence) {
			m.sinks.mu.Lock()
			defer m.sinks.mu.Unlock()

			m.sinks.wakeups[streamID] = append(m.sinks.wakeups[streamID], upTo)
		}).AnyTimes()
	m.revoker.EXPECT().Revoke(gomock.Any(), gomock.Any(), gomock.Any()).
		Do(func(_ context.Context, subject string, destination rt.StreamID) {
			m.sinks.mu.Lock()
			defer m.sinks.mu.Unlock()

			m.sinks.revocations = append(m.sinks.revocations, rt.Revocation{Subject: subject, Destination: destination})
		}).AnyTimes()

	m.fanout.EXPECT().ObserveFanout(gomock.Any()).AnyTimes()

	log, logs := logging.NewObservedTestLogger(t)
	m.logCount = func(msg string) int {
		if msg == "" {
			return logs.Len()
		}

		return logs.FilterMessage(msg).Len()
	}

	return NewEngine(EngineDeps{
		Sub:         m.sub,
		Reprovision: m.reprovisioner,
		Fanout:      m.fanout,
		Wakeups:     m.waker,
		Revocations: m.revoker,
		Reconciler:  m.reconciler,
		Sleeper:     m.sleeper,
		Logging:     log,
		Tracer:      observability.NewNoopTracerFactory(t),
		Metrics:     otelmetrics.NewNoopRealtimeMetrics(t),
	}, set), m
}

// poll は、通知が無いまま 20 秒待つ受信です。
func poll(ctx context.Context, _ int) ([]rt.Notification, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(20 * time.Second):
		return nil, nil
	}
}

// goneAfter は、d だけ待ってから受信先の消失を返す受信です。
func goneAfter(d time.Duration) func(context.Context, int) ([]rt.Notification, error) {
	return func(context.Context, int) ([]rt.Notification, error) {
		time.Sleep(d)

		return nil, xerrors.Join(rt.ErrReceivingEndGone, apperror.ErrUnavailable)
	}
}

// backoff は、d だけ待つ sleeper の振る舞いです。
func backoff(_ context.Context, d time.Duration) error {
	time.Sleep(d)

	return nil
}

func wakeup(streamID rt.StreamID, seq rt.Sequence) rt.Notification {
	return rt.Notification{
		Kind:    rt.KindWakeup,
		Wakeup:  rt.Wakeup{EventID: "e", StreamID: streamID, Sequence: seq},
		Receipt: "r-" + string(streamID),
	}
}

func revocation(subject string, destination rt.StreamID) rt.Notification {
	return rt.Notification{
		Kind:       rt.KindRevocation,
		Revocation: rt.Revocation{Subject: subject, Destination: destination},
		Receipt:    "r-" + subject,
	}
}

func TestNewEngine(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入した engine を生成する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			deps := EngineDeps{
				Sub:         mock_realtime.NewMockInstanceSubscription(ctrl),
				Reprovision: mock_ctrlrealtime.NewMockReprovisioner(ctrl),
				Fanout:      mock_ctrlrealtime.NewMockFanoutObserver(ctrl),
				Wakeups:     mock_ctrlrealtime.NewMockWaker(ctrl),
				Revocations: mock_ctrlrealtime.NewMockRevoker(ctrl),
				Reconciler:  mock_ctrlrealtime.NewMockRevocationReconciler(ctrl),
				Sleeper:     mock_clock.NewMockSleeper(ctrl),
				Logging:     logging.NewTestLogger(t),
				Tracer:      observability.NewNoopTracerFactory(t),
				Metrics:     otelmetrics.NewNoopRealtimeMetrics(t),
			}

			e := NewEngine(deps, Settings{})

			assert.Equal(t, deps.Sub, e.sub)
			assert.Equal(t, deps.Reprovision, e.reprovision)
			assert.Equal(t, deps.Fanout, e.fanout)
			assert.Equal(t, deps.Wakeups, e.wakeups)
			assert.Equal(t, deps.Revocations, e.revocations)
			assert.Equal(t, deps.Reconciler, e.reconciler)
			assert.Equal(t, deps.Sleeper, e.sleeper)
			assert.Equal(t, deps.Logging, e.logging)
			assert.NotZero(t, e.tracer)
			assert.Same(t, deps.Metrics, e.metrics)
		})

		t.Run("ゼロ値の設定は既定値に寄せる", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{})
			assert.Equal(t, Settings{BatchSize: DefaultBatchSize, ErrorBackoff: DefaultErrorBackoff}, e.set)
		})

		t.Run("指定した設定はそのまま使う", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{BatchSize: 3, ErrorBackoff: time.Second})
			assert.Equal(t, Settings{BatchSize: 3, ErrorBackoff: time.Second}, e.set)
		})

		t.Run("負の設定値も既定値に寄せる", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{BatchSize: -1, ErrorBackoff: -time.Second})
			assert.Equal(t, Settings{BatchSize: DefaultBatchSize, ErrorBackoff: DefaultErrorBackoff}, e.set)
		})
	})
}

func TestEngine_Run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受けた通知を sink へ渡して削除し、ctx 完了で nil を返す", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{BatchSize: 4})
			ctx, cancel := context.WithCancel(t.Context())
			batch := []rt.Notification{wakeup("s1", 3), wakeup("s1", 5), revocation("u1", "s1")}
			gomock.InOrder(
				m.sub.EXPECT().Receive(gomock.Any(), 4).Return(batch, nil),
				m.sub.EXPECT().Delete(gomock.Any(), batch[0]).Return(nil),
				m.sub.EXPECT().Delete(gomock.Any(), batch[1]).Return(nil),
				m.sub.EXPECT().Delete(gomock.Any(), batch[2]).DoAndReturn(func(context.Context, rt.Notification) error {
					cancel()

					return nil
				}),
			)

			require.NoError(t, e.Run(ctx))
			assert.Equal(t, map[rt.StreamID][]rt.Sequence{"s1": {5}}, m.sinks.wakeups, "同じ stream は最大の sequence 1 件に畳む")
			assert.Equal(t, []rt.Revocation{{Subject: "u1", Destination: "s1"}}, m.sinks.revocations)
		})

		t.Run("開始時点で ctx が完了していれば受信せずに nil を返す", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{})
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.NoError(t, e.Run(ctx))
		})

		t.Run("空の受信は sink を呼ばず次の受信へ進む", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			ctx, cancel := context.WithCancel(t.Context())
			gomock.InOrder(
				m.sub.EXPECT().Receive(gomock.Any(), DefaultBatchSize).Return(nil, nil),
				m.sub.EXPECT().
					Receive(gomock.Any(), DefaultBatchSize).
					DoAndReturn(func(context.Context, int) ([]rt.Notification, error) {
						cancel()

						return nil, nil
					}),
			)

			require.NoError(t, e.Run(ctx))
			assert.Empty(t, m.sinks.wakeups)
		})

		t.Run("起動の 90 秒後に、開いている接続を照合する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{})
				m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(poll).AnyTimes()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()

				require.NoError(t, e.Run(ctx))

				assert.Equal(t, []string{"begin@1m30s", "reconcile@1m30s"}, m.checks.list())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信に失敗したら記録して ErrorBackoff 待ち、続ける", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{ErrorBackoff: 7 * time.Second})
			ctx, cancel := context.WithCancel(t.Context())
			gomock.InOrder(
				m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrUnavailable),
				m.sleeper.EXPECT().Sleep(gomock.Any(), 7*time.Second).Return(nil),
				m.sub.EXPECT().
					Receive(gomock.Any(), gomock.Any()).
					DoAndReturn(func(context.Context, int) ([]rt.Notification, error) {
						cancel()

						return nil, nil
					}),
			)

			require.NoError(t, e.Run(ctx))
			assert.Equal(t, 1, m.logCount("failed to receive realtime notifications"))
		})

		t.Run("停止の取り消しは、進行中の作り直しへ届く", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var got error
			gomock.InOrder(
				m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).Return(nil, rt.ErrReceivingEndGone),
				m.reprovisioner.EXPECT().Reprovision(gomock.Any()).DoAndReturn(func(ctx context.Context) error {
					cancel()
					got = ctx.Err()

					return got
				}),
				m.sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).Return(context.Canceled),
			)

			require.NoError(t, e.Run(ctx))
			require.ErrorIs(t, got, context.Canceled)
		})

		t.Run("作り直した直後と、その 90 秒後に照合する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{})
				gomock.InOrder(
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(goneAfter(time.Minute)),
					m.reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(nil),
					m.sleeper.EXPECT().Sleep(gomock.Any(), DefaultErrorBackoff).DoAndReturn(backoff),
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(poll).AnyTimes(),
				)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()

				require.NoError(t, e.Run(ctx))

				assert.Equal(t, []string{
					"begin@1m0s", "reconcile@1m0s", "begin@2m30s", "reconcile@2m30s",
				}, m.checks.list())
			})
		})

		t.Run("照合が終わらない間も、届いた失効通知を渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{})
				m.checks.during = func(ctx context.Context) { <-ctx.Done() }
				ctx, cancel := context.WithCancel(t.Context())
				began := time.Now()
				gomock.InOrder(
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(goneAfter(0)),
					m.reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(nil),
					m.sleeper.EXPECT().Sleep(gomock.Any(), DefaultErrorBackoff).DoAndReturn(backoff),
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).
						Return([]rt.Notification{revocation("subject-2", "s1")}, nil),
					m.sub.EXPECT().Delete(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, rt.Notification) error {
						cancel()

						return nil
					}),
				)

				require.NoError(t, e.Run(ctx))

				assert.Equal(t, []string{"begin@0s", "reconcile@0s"}, m.checks.list())
				assert.Equal(t, []rt.Revocation{{Subject: "subject-2", Destination: "s1"}}, m.sinks.revocations)
				assert.Equal(t, DefaultErrorBackoff, time.Since(began), "照合の期限を待たずに渡し、停止も待たせないこと")
			})
		})

		t.Run("受信に失敗し続ける間も、照合を ErrorBackoff おきにやり直す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{ErrorBackoff: 7 * time.Second})
				m.checks.results = []error{apperror.ErrUnavailable, apperror.ErrUnavailable}
				m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrUnavailable).AnyTimes()
				m.sleeper.EXPECT().Sleep(gomock.Any(), 7*time.Second).DoAndReturn(backoff).AnyTimes()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()

				require.NoError(t, e.Run(ctx))

				assert.Equal(t, []string{
					"begin@1m30s", "reconcile@1m30s", "reconcile@1m37s", "reconcile@1m44s",
				}, m.checks.list())
			})
		})

		t.Run("照合が残っている間にまた作り直したら、対象を取り直す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{})
				m.checks.results = []error{apperror.ErrUnavailable, apperror.ErrUnavailable}
				m.reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(nil).Times(2)
				m.sleeper.EXPECT().Sleep(gomock.Any(), DefaultErrorBackoff).DoAndReturn(backoff).Times(2)
				gomock.InOrder(
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(goneAfter(0)),
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(goneAfter(2*time.Second)),
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(poll).AnyTimes(),
				)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()

				require.NoError(t, e.Run(ctx))

				assert.Equal(t, []string{
					"begin@0s", "reconcile@0s", "reconcile@5s", "begin@7s", "reconcile@7s", "begin@1m37s", "reconcile@1m37s",
				}, m.checks.list())
			})
		})

		t.Run("削除で受信先の消失が分かっても、次の受信から作り直して照合する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{})
				gomock.InOrder(
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).Return([]rt.Notification{wakeup("s1", 1)}, nil),
					m.sub.EXPECT().Delete(gomock.Any(), gomock.Any()).
						Return(xerrors.Join(rt.ErrReceivingEndGone, apperror.ErrUnavailable)),
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(goneAfter(0)),
					m.reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(nil),
					m.sleeper.EXPECT().Sleep(gomock.Any(), DefaultErrorBackoff).DoAndReturn(backoff),
					m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(poll).AnyTimes(),
				)
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()

				require.NoError(t, e.Run(ctx))

				assert.Equal(t, []string{"begin@0s", "reconcile@0s"}, m.checks.list())
			})
		})

		t.Run("作り直しに失敗しても、それを契機には照合しない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				e, m := newEngine(t, Settings{})
				m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).DoAndReturn(goneAfter(0)).AnyTimes()
				m.reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(apperror.ErrUnavailable).AnyTimes()
				m.sleeper.EXPECT().Sleep(gomock.Any(), DefaultErrorBackoff).DoAndReturn(backoff).AnyTimes()
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()

				require.NoError(t, e.Run(ctx))

				assert.Empty(t, m.checks.list())
			})
		})

		t.Run("受信先の消失なら backoff の前に作り直しを試みる", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{ErrorBackoff: 7 * time.Second})
			ctx, cancel := context.WithCancel(t.Context())
			gone := xerrors.Join(rt.ErrReceivingEndGone, apperror.ErrUnavailable)
			gomock.InOrder(
				m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).Return(nil, gone),
				m.reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(nil),
				m.sleeper.EXPECT().Sleep(gomock.Any(), 7*time.Second).Return(nil),
				m.sub.EXPECT().
					Receive(gomock.Any(), gomock.Any()).
					DoAndReturn(func(context.Context, int) ([]rt.Notification, error) {
						cancel()

						return nil, nil
					}),
			)

			require.NoError(t, e.Run(ctx))
			assert.Equal(t, 1, m.logCount("reprovisioned the realtime receiving end"))
		})

		t.Run("backoff 中に ctx が完了すれば nil を返す", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			m.sub.EXPECT().Receive(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrUnavailable)
			m.sleeper.EXPECT().Sleep(gomock.Any(), DefaultErrorBackoff).Return(context.Canceled)

			require.NoError(t, e.Run(t.Context()))
		})

		t.Run("ctx 完了で受信が失敗しても記録せずに nil を返す", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			ctx, cancel := context.WithCancel(t.Context())
			m.sub.EXPECT().
				Receive(gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, int) ([]rt.Notification, error) {
					cancel()

					return nil, apperror.ErrCanceled
				})

			require.NoError(t, e.Run(ctx))
			assert.Equal(t, 0, m.logCount(""))
		})
	})
}

func TestEngine_dispatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種別の無い通知は警告して削除する", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			unknown := rt.Notification{Receipt: "r-x"}
			m.sub.EXPECT().Delete(gomock.Any(), unknown).Return(nil)

			e.dispatch(t.Context(), e.logging, []rt.Notification{unknown})

			assert.Equal(t, 1, m.logCount("discarding realtime notifications of unknown kind"))
			assert.Empty(t, m.sinks.wakeups)
		})

		t.Run("空の受信は何もしない", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			e.dispatch(t.Context(), e.logging, nil)

			assert.Equal(t, 0, m.logCount(""))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("削除に失敗しても sink へは渡し済みで、失敗を記録して続ける", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			batch := []rt.Notification{wakeup("s1", 1), wakeup("s2", 2)}
			m.sub.EXPECT().Delete(gomock.Any(), batch[0]).Return(apperror.ErrUnavailable)
			m.sub.EXPECT().Delete(gomock.Any(), batch[1]).Return(nil)

			e.dispatch(t.Context(), e.logging, batch)

			assert.Len(t, m.sinks.wakeups, 2)
			assert.Equal(t, 1, m.logCount("failed to delete realtime notification"))
		})

		t.Run("停止中の削除失敗は記録しない", func(t *testing.T) {
			t.Parallel()

			e, m := newEngine(t, Settings{})
			batch := []rt.Notification{wakeup("s1", 1)}
			ctx, cancel := context.WithCancel(t.Context())
			m.sub.EXPECT().Delete(gomock.Any(), batch[0]).DoAndReturn(func(context.Context, rt.Notification) error {
				cancel()

				return apperror.ErrCanceled
			})

			e.dispatch(ctx, e.logging, batch)

			assert.Len(t, m.sinks.wakeups, 1)
			assert.Equal(t, 0, m.logCount("failed to delete realtime notification"))
		})
	})
}

func Test_coalesce(t *testing.T) {
	t.Parallel()

	wakeups, revocations, unknown := coalesce([]rt.Notification{
		wakeup("s1", 3), wakeup("s2", 1), wakeup("s1", 9), wakeup("s1", 4),
		revocation("u1", "s1"), revocation("u2", "s2"),
		{Receipt: "r-unknown"},
		{Kind: "other", Receipt: "r-other"},
	})

	assert.Equal(t, map[rt.StreamID]rt.Sequence{"s1": 9, "s2": 1}, wakeups, "stream ごとに最大の sequence")
	assert.Equal(
		t,
		[]rt.Revocation{{Subject: "u1", Destination: "s1"}, {Subject: "u2", Destination: "s2"}},
		revocations,
	)
	assert.Equal(t, 2, unknown)
}

func TestEngine_repairIfGone(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信先の消失なら作り直しを 1 度だけ試みる", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{})
			ctrl := gomock.NewController(t)
			reprovisioner := mock_ctrlrealtime.NewMockReprovisioner(ctrl)
			reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(nil).Times(1)
			e.reprovision = reprovisioner

			log, logs := logging.NewObservedTestLogger(t)
			assert.True(t, e.repairIfGone(t.Context(), log, xerrors.Join(rt.ErrReceivingEndGone, xerrors.New("gone"))))

			assert.Equal(t, 1, logs.FilterMessage("reprovisioned the realtime receiving end").Len())
		})

		t.Run("受信先の消失でなければ作り直さない", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{})
			ctrl := gomock.NewController(t)
			reprovisioner := mock_ctrlrealtime.NewMockReprovisioner(ctrl)
			e.reprovision = reprovisioner

			log, logs := logging.NewObservedTestLogger(t)
			assert.False(t, e.repairIfGone(t.Context(), log, xerrors.New("transient")))

			assert.Equal(t, 0, logs.Len())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止中の作り直し失敗は記録しない", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{})
			ctrl := gomock.NewController(t)
			reprovisioner := mock_ctrlrealtime.NewMockReprovisioner(ctrl)
			e.reprovision = reprovisioner

			ctx, cancel := context.WithCancel(t.Context())
			reprovisioner.EXPECT().Reprovision(gomock.Any()).
				DoAndReturn(func(context.Context) error {
					cancel()

					return xerrors.New("stopping")
				})

			log, logs := logging.NewObservedTestLogger(t)
			assert.False(t, e.repairIfGone(ctx, log, xerrors.Join(rt.ErrReceivingEndGone, xerrors.New("gone"))))

			assert.Equal(t, 0, logs.Len())
		})

		t.Run("作り直しに失敗しても止まらない（次の周回で再び試みる）", func(t *testing.T) {
			t.Parallel()

			e, _ := newEngine(t, Settings{})
			ctrl := gomock.NewController(t)
			reprovisioner := mock_ctrlrealtime.NewMockReprovisioner(ctrl)
			reprovisioner.EXPECT().Reprovision(gomock.Any()).Return(xerrors.New("still deleting")).Times(1)
			e.reprovision = reprovisioner

			log, logs := logging.NewObservedTestLogger(t)
			assert.False(t, e.repairIfGone(t.Context(), log, xerrors.Join(rt.ErrReceivingEndGone, xerrors.New("gone"))))

			assert.Equal(t, 1, logs.FilterMessage("failed to reprovision the realtime receiving end").Len())
		})
	})
}

func TestReprovisionFunc_Reprovision(t *testing.T) {
	t.Parallel()

	called := false
	var f Reprovisioner = ReprovisionFunc(func(context.Context) error {
		called = true

		return nil
	})

	require.NoError(t, f.Reprovision(t.Context()))
	assert.True(t, called)
}

package stream

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"
	rttestkit "go-boilerplate/internal/usecase/boundary/realtime/testkit"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	"go-boilerplate/pkg/xerrors"
)

func newReconcilerForTest(t *testing.T) (*RevocationReconciler, *Registry, *mock_ucrealtime.MockRevocationChecker) {
	t.Helper()

	reg, _, _ := testRegistry(t, Settings{})
	checker := mock_ucrealtime.NewMockRevocationChecker(gomock.NewController(t))

	return NewRevocationReconciler(reg, checker), reg, checker
}

// answer は、statuses の組だけを渡し、err を返す照合です。
func answer(statuses map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus, err error) func(
	context.Context, []ucrealtime.RevocationTarget, func(ucrealtime.RevocationTarget, ucrealtime.RevocationStatus),
) error {
	return func(
		_ context.Context, _ []ucrealtime.RevocationTarget,
		settle func(ucrealtime.RevocationTarget, ucrealtime.RevocationStatus),
	) error {
		for target, status := range statuses {
			settle(target, status)
		}

		return err
	}
}

func openConn(t *testing.T, reg *Registry, subject string, destination rt.StreamID, issuedAt time.Time) *connection {
	t.Helper()

	conn, err := reg.register(StreamRequest{Subject: subject, Destination: destination, IssuedAt: issuedAt})
	require.NoError(t, err)

	return conn
}

// runEngineRecreatedAfter は、d の後に受信先を 1 度作り直し、通知は何も受け取らない engine を、reg に繋いで回します。
func runEngineRecreatedAfter(t *testing.T, reg *Registry, tickets rt.StreamTicketStore, d time.Duration) {
	t.Helper()

	sub := mock_rt.NewMockInstanceSubscription(gomock.NewController(t))
	gomock.InOrder(
		sub.EXPECT().Receive(gomock.Any(), gomock.Any()).
			DoAndReturn(func(context.Context, int) ([]rt.Notification, error) {
				time.Sleep(d)

				return nil, xerrors.Join(rt.ErrReceivingEndGone, apperror.ErrUnavailable)
			}),
		sub.EXPECT().Receive(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, _ int) ([]rt.Notification, error) {
				<-ctx.Done()

				return nil, ctx.Err()
			}).AnyTimes(),
	)

	tf := observability.NewNoopTracerFactory(t)
	engine := ctrlrealtime.NewEngine(ctrlrealtime.EngineDeps{
		Sub:         sub,
		Reprovision: ctrlrealtime.ReprovisionFunc(func(context.Context) error { return nil }),
		Fanout:      ucrealtime.NewHealth(rttestkit.NewEventLog()),
		Wakeups:     reg,
		Revocations: reg,
		Reconciler:  NewRevocationReconciler(reg, ucrealtime.NewRevocationChecker(tickets, tf)),
		Sleeper:     clocktestkit.NewNoopSleeper(t),
		Logging:     logging.NewTestLogger(t),
		Tracer:      tf,
		Metrics:     otelmetrics.NewNoopRealtimeMetrics(t),
	}, ctrlrealtime.Settings{})

	go func() { _ = engine.Run(t.Context()) }()
}

func TestNewRevocationReconciler(t *testing.T) {
	t.Parallel()

	reg, _, _ := testRegistry(t, Settings{})
	checker := mock_ucrealtime.NewMockRevocationChecker(gomock.NewController(t))

	r := NewRevocationReconciler(reg, checker)

	assert.Same(t, reg, r.registry)
	assert.Same(t, checker, r.checker)
	assert.Empty(t, r.pending)
}

func TestRevocationReconciler_Begin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前回の残りを捨て、いま開いている接続を対象にする", func(t *testing.T) {
			t.Parallel()

			r, reg, _ := newReconcilerForTest(t)
			gone := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			r.Begin()
			reg.unregister(context.Background(), gone)
			kept := openConn(t, reg, "subject-2", "stream-1", grantIssuedAt)

			r.Begin()

			assert.Equal(t, map[ucrealtime.RevocationTarget][]*connection{
				{Subject: "subject-2", Destination: "stream-1"}: {kept},
			}, r.pending)
		})
	})
}

func TestRevocationReconciler_Reconcile(t *testing.T) {
	t.Parallel()

	target := ucrealtime.RevocationTarget{Subject: "subject-1", Destination: "stream-1"}
	other := ucrealtime.RevocationTarget{Subject: "subject-2", Destination: "stream-1"}
	revoked := ucrealtime.RevocationStatus{Revoked: true, Until: grantIssuedAt}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効した接続だけを STOP で閉じる", func(t *testing.T) {
			t.Parallel()

			r, reg, checker := newReconcilerForTest(t)
			lost := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			kept := openConn(t, reg, "subject-2", "stream-1", grantIssuedAt)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checker.EXPECT().Check(ctx, gomock.InAnyOrder([]ucrealtime.RevocationTarget{target, other}), gomock.Any()).
				DoAndReturn(answer(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked, other: {}}, nil))
			r.Begin()

			require.NoError(t, r.Reconcile(ctx))

			require.True(t, lost.closed())
			assert.Equal(t, closeReasonRevoked, lost.reason)
			got, ok := lost.takeControl()
			require.True(t, ok)
			assert.Equal(t, "STOP", string(got.Action))
			assert.False(t, kept.closed())
			assert.Empty(t, r.pending)
		})

		t.Run("同じ組の接続は 1 度だけ照合し、失効の後に発行された ticket の接続は閉じない", func(t *testing.T) {
			t.Parallel()

			r, reg, checker := newReconcilerForTest(t)
			before := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			after := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt.Add(time.Nanosecond))
			checker.EXPECT().Check(gomock.Any(), []ucrealtime.RevocationTarget{target}, gomock.Any()).
				DoAndReturn(answer(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked}, nil))
			r.Begin()

			require.NoError(t, r.Reconcile(t.Context()))

			assert.True(t, before.closed())
			assert.False(t, after.closed())
		})

		t.Run("開いている接続が無ければ照合しない", func(t *testing.T) {
			t.Parallel()

			r, _, _ := newReconcilerForTest(t)
			r.Begin()

			require.NoError(t, r.Reconcile(t.Context()))
		})

		t.Run("照合の間に別の理由で閉じた接続は、先の理由のまま残す", func(t *testing.T) {
			t.Parallel()

			r, reg, checker := newReconcilerForTest(t)
			conn := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			checker.EXPECT().Check(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(
				_ context.Context, _ []ucrealtime.RevocationTarget,
				settle func(ucrealtime.RevocationTarget, ucrealtime.RevocationStatus),
			) error {
				reg.unregister(context.Background(), conn)
				settle(target, revoked)

				return nil
			})
			r.Begin()

			require.NoError(t, r.Reconcile(t.Context()))

			assert.Equal(t, closeReasonCanceled, conn.reason)
		})

		t.Run("照合を始めた後に登録された接続は、同じ組でも対象にしない", func(t *testing.T) {
			t.Parallel()

			r, reg, checker := newReconcilerForTest(t)
			before := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)

			var added *connection
			checker.EXPECT().Check(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(
				_ context.Context, _ []ucrealtime.RevocationTarget,
				settle func(ucrealtime.RevocationTarget, ucrealtime.RevocationStatus),
			) error {
				added = openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
				settle(target, revoked)

				return nil
			})
			r.Begin()

			require.NoError(t, r.Reconcile(t.Context()))

			assert.True(t, before.closed())
			assert.False(t, added.closed())
		})

		t.Run("作り直しの直後の照合より後に失効し、通知も届かない接続を、90 秒後の照合で閉じる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reg, _, _ := testRegistry(t, Settings{})
				tickets := rttestkit.NewStreamTicketStore()
				runEngineRecreatedAfter(t, reg, tickets, time.Minute)
				conn := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)

				time.Sleep(70 * time.Second)
				require.NoError(t, tickets.Invalidate(t.Context(), rt.TicketRevocation{
					Subject: "subject-1", Destination: "stream-1", RevokedUntil: grantIssuedAt,
				}))
				time.Sleep(79 * time.Second)
				assert.False(t, conn.closed(), "起動から数えた 90 秒では照合しないこと")

				time.Sleep(2 * time.Second)
				require.True(t, conn.closed())
				assert.Equal(t, closeReasonRevoked, conn.reason)
				got, ok := conn.takeControl()
				require.True(t, ok)
				assert.Equal(t, "STOP", string(got.Action))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めた分は閉じ、読めなかった接続だけを次へ残す", func(t *testing.T) {
			t.Parallel()

			r, reg, checker := newReconcilerForTest(t)
			lost := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			unread := openConn(t, reg, "subject-2", "stream-1", grantIssuedAt)
			gomock.InOrder(
				checker.EXPECT().Check(gomock.Any(), gomock.Len(2), gomock.Any()).
					DoAndReturn(answer(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked}, apperror.ErrUnavailable)),
				checker.EXPECT().Check(gomock.Any(), []ucrealtime.RevocationTarget{other}, gomock.Any()).
					DoAndReturn(answer(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{other: revoked}, nil)),
			)
			r.Begin()

			require.ErrorIs(t, r.Reconcile(t.Context()), apperror.ErrUnavailable)
			assert.True(t, lost.closed())
			assert.False(t, unread.closed(), "失効かどうか分からないだけでは閉じないこと")

			require.NoError(t, r.Reconcile(t.Context()))
			assert.True(t, unread.closed())
		})
	})
}

func TestRevocationReconciler_targets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた接続を対象から外し、残りの組を重複なく返す", func(t *testing.T) {
			t.Parallel()

			r, reg, _ := newReconcilerForTest(t)
			openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			closing := openConn(t, reg, "subject-2", "stream-1", grantIssuedAt)
			r.Begin()
			closing.close(closeReasonClientGone)

			assert.Equal(t, []ucrealtime.RevocationTarget{{Subject: "subject-1", Destination: "stream-1"}}, r.targets())
			assert.NotContains(t, r.pending, ucrealtime.RevocationTarget{Subject: "subject-2", Destination: "stream-1"})
		})
	})
}

func TestRevocationReconciler_settle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効した接続を閉じ、失効していなくても組を対象から外す", func(t *testing.T) {
			t.Parallel()

			r, reg, _ := newReconcilerForTest(t)
			lost := openConn(t, reg, "subject-1", "stream-1", grantIssuedAt)
			kept := openConn(t, reg, "subject-2", "stream-1", grantIssuedAt)
			r.Begin()

			r.settle(ucrealtime.RevocationTarget{Subject: "subject-1", Destination: "stream-1"},
				ucrealtime.RevocationStatus{Revoked: true, Until: grantIssuedAt})
			r.settle(ucrealtime.RevocationTarget{Subject: "subject-2", Destination: "stream-1"},
				ucrealtime.RevocationStatus{})

			assert.True(t, lost.closed())
			assert.False(t, kept.closed())
			assert.Empty(t, r.pending)
		})
	})
}

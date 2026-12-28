package stream

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
)

func newReconcilerForTest(t *testing.T) (*RevocationReconciler, *Registry, *mock_ucrealtime.MockRevocationChecker) {
	t.Helper()

	reg, _, _ := testRegistry(t, Settings{})
	checker := mock_ucrealtime.NewMockRevocationChecker(gomock.NewController(t))

	return NewRevocationReconciler(reg, checker), reg, checker
}

func openConn(t *testing.T, reg *Registry, subject string, destination rt.StreamID, issuedAt time.Time) *connection {
	t.Helper()

	conn, err := reg.register(StreamRequest{Subject: subject, Destination: destination, IssuedAt: issuedAt})
	require.NoError(t, err)

	return conn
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

			assert.Equal(t, map[uint64]*connection{kept.id: kept}, r.pending)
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
			checker.EXPECT().Check(ctx, gomock.InAnyOrder([]ucrealtime.RevocationTarget{target, other})).
				Return(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked, other: {}}, nil)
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
			checker.EXPECT().Check(gomock.Any(), []ucrealtime.RevocationTarget{target}).
				Return(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked}, nil)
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
			checker.EXPECT().Check(gomock.Any(), gomock.Any()).DoAndReturn(func(
				context.Context, []ucrealtime.RevocationTarget,
			) (map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus, error) {
				reg.unregister(context.Background(), conn)

				return map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked}, nil
			})
			r.Begin()

			require.NoError(t, r.Reconcile(t.Context()))

			assert.Equal(t, closeReasonCanceled, conn.reason)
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
				checker.EXPECT().Check(gomock.Any(), gomock.Len(2)).
					Return(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{target: revoked}, apperror.ErrUnavailable),
				checker.EXPECT().Check(gomock.Any(), []ucrealtime.RevocationTarget{other}).
					Return(map[ucrealtime.RevocationTarget]ucrealtime.RevocationStatus{other: revoked}, nil),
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
			assert.Len(t, r.pending, 2)
			assert.NotContains(t, r.pending, closing.id)
		})
	})
}

func Test_revocationTarget(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ucrealtime.RevocationTarget{Subject: "subject-1", Destination: "stream-1"}, revocationTarget(testConn()))
}

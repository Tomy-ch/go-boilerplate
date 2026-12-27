package realtime

import (
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
	rttestkit "go-boilerplate/internal/usecase/boundary/realtime/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var revokedAt = time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)

// revocation は、revokedAt の失効で store へ渡るべき記録です。
var revocation = rt.TicketRevocation{
	Subject: "subject-1", Destination: "stream-1",
	RevokedUntil: revokedAt.Add(2 * time.Minute), ExpiresAt: revokedAt.Add(2 * time.Hour),
}

// errNotifyOff は、通知側の失敗を store 側の失敗（errStoreOff）と区別するための sentinel です。
var errNotifyOff = xerrors.Wrap(apperror.ErrUnavailable, "notify off")

func newRevoker(
	t *testing.T,
) (*accessRevoker, *mock_realtime.MockStreamTicketStore, *mock_realtime.MockRevocationNotifier) {
	t.Helper()

	ctrl := gomock.NewController(t)
	tickets := mock_realtime.NewMockStreamTicketStore(ctrl)
	notifier := mock_realtime.NewMockRevocationNotifier(ctrl)

	return &accessRevoker{
		tickets:  tickets,
		notifier: notifier,
		clock:    clocktestkit.NewMockClock(t, revokedAt),
		tracer:   observability.NewNoopTracerFactory(t).Usecase(),
	}, tickets, notifier
}

func TestNewAccessRevoker(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	tickets := mock_realtime.NewMockStreamTicketStore(ctrl)
	notifier := mock_realtime.NewMockRevocationNotifier(ctrl)

	clk := clocktestkit.NewMockClock(t, revokedAt)

	r, ok := NewAccessRevoker(tickets, notifier, clk, observability.NewNoopTracerFactory(t)).(*accessRevoker)

	require.True(t, ok)
	assert.Same(t, tickets, r.tickets)
	assert.Same(t, notifier, r.notifier)
	assert.Equal(t, clk, r.clock)
	assert.NotNil(t, r.tracer)
}

// TestRevocationBounds は、失効の記録を支える固定値どうしの関係を固定します（production の対応物は無い）。
func TestRevocationBounds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("発行要求の制限時間の後に、時計のずれのための 30 秒が余白に残る", func(t *testing.T) {
			t.Parallel()

			assert.GreaterOrEqual(t, RevocationMargin-MaxIssueRequestTimeout, 30*time.Second)
		})
	})
}

func Test_accessRevoker_Revoke(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ticketを無効にしてから全instanceへ通知する", func(t *testing.T) {
			t.Parallel()

			r, tickets, notifier := newRevoker(t)
			gomock.InOrder(
				tickets.EXPECT().Invalidate(gomock.Any(), revocation).Return(nil),
				notifier.EXPECT().NotifyRevoked(gomock.Any(), "subject-1", rt.StreamID("stream-1")).Return(nil),
			)

			require.NoError(t, r.Revoke(t.Context(), "subject-1", "stream-1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無効化に失敗すれば通知せずstoreのエラーを返す", func(t *testing.T) {
			t.Parallel()

			r, tickets, _ := newRevoker(t)
			tickets.EXPECT().Invalidate(gomock.Any(), revocation).Return(errStoreOff)

			err := r.Revoke(t.Context(), "subject-1", "stream-1")
			require.ErrorIs(t, err, errStoreOff)
			require.NotErrorIs(t, err, ErrTicketInvalid)
		})

		t.Run("通知に失敗しても無効化は済んでおりそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			r, tickets, notifier := newRevoker(t)
			tickets.EXPECT().Invalidate(gomock.Any(), revocation).Return(nil)
			notifier.EXPECT().NotifyRevoked(gomock.Any(), "subject-1", rt.StreamID("stream-1")).Return(errNotifyOff)

			err := r.Revoke(t.Context(), "subject-1", "stream-1")
			require.ErrorIs(t, err, errNotifyOff)
			require.NotErrorIs(t, err, errStoreOff)
			require.NotErrorIs(t, err, ErrTicketInvalid)
		})

		t.Run("通知に失敗した後にやり直すと、残っている記録のまま通知まで進む", func(t *testing.T) {
			t.Parallel()

			r, _, notifier := newRevoker(t)
			store := rttestkit.NewStreamTicketStore()
			r.tickets = store
			require.NoError(t, store.Save(t.Context(), rt.StreamTicket{
				Hash: "h1", Subject: "subject-1", Destination: "stream-1",
				IssuedAt: revokedAt, ExpiresAt: revokedAt.Add(TicketTTL),
			}))
			gomock.InOrder(
				notifier.EXPECT().NotifyRevoked(gomock.Any(), "subject-1", rt.StreamID("stream-1")).Return(errNotifyOff),
				notifier.EXPECT().NotifyRevoked(gomock.Any(), "subject-1", rt.StreamID("stream-1")).Return(nil),
			)
			require.ErrorIs(t, r.Revoke(t.Context(), "subject-1", "stream-1"), errNotifyOff)
			_, ok, err := store.Find(t.Context(), "h1", "stream-1", revokedAt)
			require.NoError(t, err)
			require.False(t, ok, "通知に失敗しても無効化は残ること")

			require.NoError(t, r.Revoke(t.Context(), "subject-1", "stream-1"))

			_, ok, err = store.Find(t.Context(), "h1", "stream-1", revokedAt)
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})
}

package inquiry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	domainuser "go-boilerplate/internal/domain/user"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

// newTestAuthn は、テスト用の認証結果を組み立てます。
func newTestAuthn(t *testing.T) *authbd.Authn {
	t.Helper()
	authn, err := authbd.New("user-john-doe", "http://localhost:2010/default", nil, nil)
	require.NoError(t, err)
	return authn
}

// newResolvedAuthn は、内部ユーザー ID を解決済みの認証結果を組み立てます。
func newResolvedAuthn(t *testing.T, userID uuid.UUID) *authbd.Authn {
	t.Helper()
	authn, err := newTestAuthn(t).WithUserID(userID)
	require.NoError(t, err)
	return authn
}

func Test_usecase_IssueStreamTicket(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自分の問い合わせを宛先にしたticketを発行する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			var captured ucrealtime.IssueTicketInput
			gomock.InOrder(
				d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil),
				d.userRepo.EXPECT().FindByID(gomock.Any(), userID).Return(&domainuser.User{}, nil),
			)
			d.sequences.EXPECT().Current(gomock.Any(), rt.StreamID(i.ID().String())).Return(rt.Sequence(4), true, nil)
			d.tickets.EXPECT().Issue(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in ucrealtime.IssueTicketInput) (ucrealtime.TicketView, error) {
					captured = in
					return ucrealtime.TicketView{Value: "raw-ticket", ExpiresAt: baseTime}, nil
				},
			)

			view, err := u.IssueStreamTicket(context.Background(), IssueStreamTicketParams{UserID: userID})

			require.NoError(t, err)
			assert.Equal(t, TicketView{Ticket: "raw-ticket", StreamID: i.ID().String(), ExpiresAt: baseTime}, view)
			assert.Equal(t, userID.String(), captured.Subject)
			assert.Equal(t, rt.StreamID(i.ID().String()), captured.Destination)
			assert.Equal(t, "inquiry:read", captured.Scope)
			assert.Equal(t, rt.Sequence(4), captured.InitialCursor)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購読する問い合わせが無ければNotFoundを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)

			_, err := u.IssueStreamTicket(context.Background(), IssueStreamTicketParams{UserID: userID})

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("問い合わせがあっても退会していればticketを発行せずNotFoundを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(newTestInquiry(t, userID), nil)
			d.userRepo.EXPECT().FindByID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)

			_, err := u.IssueStreamTicket(context.Background(), IssueStreamTicketParams{UserID: userID})

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("退会していないことを確かめられなければticketを発行せずそのエラーを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(newTestInquiry(t, userID), nil)
			d.userRepo.EXPECT().FindByID(gomock.Any(), userID).Return(nil, apperror.ErrUnavailable)

			_, err := u.IssueStreamTicket(context.Background(), IssueStreamTicketParams{UserID: userID})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

func Test_usecase_IssueFeedTicket(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("feedを宛先にしたticketを発行する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "operator")
			authn := newResolvedAuthn(t, userID)

			var captured ucrealtime.IssueTicketInput
			d.authz.EXPECT().Authorize(gomock.Any(), authn, authz.ActionInquiryFeedSubscribe, gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), feedStreamID).Return(rt.Sequence(11), true, nil)
			d.tickets.EXPECT().Issue(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in ucrealtime.IssueTicketInput) (ucrealtime.TicketView, error) {
					captured = in
					return ucrealtime.TicketView{Value: "raw-feed-ticket", ExpiresAt: baseTime}, nil
				},
			)

			view, err := u.IssueFeedTicket(context.Background(), authn)

			require.NoError(t, err)
			assert.Equal(t, TicketView{Ticket: "raw-feed-ticket", StreamID: feedStreamID.String(), ExpiresAt: baseTime}, view)
			assert.Equal(t, feedStreamID, captured.Destination)
			assert.Equal(t, userID.String(), captured.Subject)
			assert.Equal(t, "inquiry-feed:read", captured.Scope)
			assert.Equal(t, rt.Sequence(11), captured.InitialCursor)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可が拒否された場合は発行しない", func(t *testing.T) {
			t.Parallel()

			authn := newResolvedAuthn(t, uuidtestkit.NewTestFromSalt(t, "caller"))
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			u, d := newTestUsecase(t)

			d.authz.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionInquiryFeedSubscribe, authz.NewResource("inquiry", nil)).
				Return(denied)

			actual, err := u.IssueFeedTicket(context.Background(), authn)

			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("認可が通っても、内部ユーザーIDが未解決なら発行しない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			authn := newTestAuthn(t)

			d.authz.EXPECT().Authorize(gomock.Any(), authn, authz.ActionInquiryFeedSubscribe, gomock.Any()).Return(nil)

			_, err := u.IssueFeedTicket(context.Background(), authn)

			require.ErrorIs(t, err, authbd.ErrUserIDUnresolved)
		})
	})
}

func Test_usecase_issueTicket(t *testing.T) {
	t.Parallel()

	userID := uuidtestkit.NewTestFromSalt(t, "user")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未採番のstreamでは開始位置を0にする", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			var captured ucrealtime.IssueTicketInput
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(7), false, nil)
			d.tickets.EXPECT().Issue(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in ucrealtime.IssueTicketInput) (ucrealtime.TicketView, error) {
					captured = in
					return ucrealtime.TicketView{Value: "raw", ExpiresAt: baseTime}, nil
				},
			)

			_, err := u.issueTicket(context.Background(), userID, rt.StreamID("s"), conversationScope)

			require.NoError(t, err)
			assert.Equal(t, rt.Sequence(0), captured.InitialCursor)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ユーザーIDがゼロ値なら発行しない", func(t *testing.T) {
			t.Parallel()
			u, _ := newTestUsecase(t)

			_, err := u.issueTicket(context.Background(), uuid.UUID{}, rt.StreamID("s"), conversationScope)

			require.ErrorIs(t, err, authbd.ErrUserIDZero)
		})

		t.Run("現在位置を読めなければ発行しない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			wantErr := xerrors.New("current failed")

			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(0), false, wantErr)

			_, err := u.issueTicket(context.Background(), userID, rt.StreamID("s"), conversationScope)

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("発行の失敗はそのまま返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			wantErr := xerrors.New("issue failed")

			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(1), true, nil)
			d.tickets.EXPECT().Issue(gomock.Any(), gomock.Any()).Return(ucrealtime.TicketView{}, wantErr)

			_, err := u.issueTicket(context.Background(), userID, rt.StreamID("s"), conversationScope)

			require.ErrorIs(t, err, wantErr)
		})
	})
}

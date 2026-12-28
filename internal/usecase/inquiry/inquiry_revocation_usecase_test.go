package inquiry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

// revocationDeps は、失効のユースケースのテストで差し替える依存の束です。
type revocationDeps struct {
	repo    *mock_inquiry.MockRepository
	revoker *mock_ucrealtime.MockAccessRevoker
}

// newTestRevocation は、すべての依存をモックにした失効のユースケースを組み立てます。
func newTestRevocation(t *testing.T) (*revocationUsecase, revocationDeps) {
	t.Helper()
	ctrl := gomock.NewController(t)
	d := revocationDeps{
		repo:    mock_inquiry.NewMockRepository(ctrl),
		revoker: mock_ucrealtime.NewMockAccessRevoker(ctrl),
	}

	return &revocationUsecase{
		repo:    d.repo,
		revoker: d.revoker,
		tracer:  observability.NewMockUsecaseLayerTracer(t),
	}, d
}

func TestNewRevocation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を保持したユースケースを生成する", func(t *testing.T) {
			t.Parallel()
			_, d := newTestRevocation(t)
			tf := observability.NewNoopTracerFactory(t)

			expected := &revocationUsecase{repo: d.repo, revoker: d.revoker, tracer: tf.Usecase()}
			assert.Equal(t, expected, NewRevocation(d.repo, d.revoker, tf))
		})
	})
}

func Test_revocationUsecase_RevokeStreamAccess(t *testing.T) {
	t.Parallel()

	const feed = rt.StreamID("inquiry-feed")
	userID := uuidtestkit.NewTestFromSalt(t, "user")
	subject := userID.String()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ユーザーIDをsubjectとして、会話とfeedを1回ずつ失効させる", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			i := newTestInquiry(t, userID)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, rt.StreamID(i.ID().String())).Return(nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, feed).Return(nil)

			require.NoError(t, u.RevokeStreamAccess(context.Background(), userID))
		})

		t.Run("会話が無ければfeedだけを失効させる", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).
				Return(nil, xerrors.Join(apperror.ErrNotFound, xerrors.New("no rows")))
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, feed).Return(nil)

			require.NoError(t, u.RevokeStreamAccess(context.Background(), userID))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("会話を引けなくてもfeedは失効させ、会話の失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrUnavailable)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, feed).Return(nil)

			require.ErrorIs(t, u.RevokeStreamAccess(context.Background(), userID), apperror.ErrUnavailable)
		})

		t.Run("会話の失効だけが失敗してもfeedは失効させ、その失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			i := newTestInquiry(t, userID)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, rt.StreamID(i.ID().String())).Return(apperror.ErrUnavailable)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, feed).Return(nil)

			require.ErrorIs(t, u.RevokeStreamAccess(context.Background(), userID), apperror.ErrUnavailable)
		})

		t.Run("feedと会話の両方の失効が失敗したら、両方の失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			i := newTestInquiry(t, userID)
			errFeed, errConversation := xerrors.New("feed"), xerrors.New("conversation")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, feed).Return(errFeed)
			d.revoker.EXPECT().Revoke(gomock.Any(), subject, rt.StreamID(i.ID().String())).Return(errConversation)

			err := u.RevokeStreamAccess(context.Background(), userID)

			require.ErrorIs(t, err, errFeed)
			require.ErrorIs(t, err, errConversation)
		})
	})
}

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
	mock_auth "go-boilerplate/internal/usecase/boundary/auth/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

// revocationDeps は、失効のユースケースのテストで差し替える依存の束です。
type revocationDeps struct {
	repo     *mock_inquiry.MockRepository
	subjects *mock_auth.MockSubjectFinder
	revoker  *mock_ucrealtime.MockAccessRevoker
}

// newTestRevocation は、すべての依存をモックにした失効のユースケースを組み立てます。
func newTestRevocation(t *testing.T) (*revocationUsecase, revocationDeps) {
	t.Helper()
	ctrl := gomock.NewController(t)
	d := revocationDeps{
		repo:     mock_inquiry.NewMockRepository(ctrl),
		subjects: mock_auth.NewMockSubjectFinder(ctrl),
		revoker:  mock_ucrealtime.NewMockAccessRevoker(ctrl),
	}

	return &revocationUsecase{
		repo:     d.repo,
		subjects: d.subjects,
		revoker:  d.revoker,
		tracer:   observability.NewMockUsecaseLayerTracer(t),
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

			expected := &revocationUsecase{
				repo: d.repo, subjects: d.subjects, revoker: d.revoker, tracer: tf.Usecase(),
			}
			assert.Equal(t, expected, NewRevocation(d.repo, d.subjects, d.revoker, tf))
		})
	})
}

func Test_revocationUsecase_RevokeStreamAccess(t *testing.T) {
	t.Parallel()

	const feed = rt.StreamID("inquiry-feed")
	userID := uuidtestkit.NewTestFromSalt(t, "user")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのsubjectについて会話とfeedの両方を失効させる", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			i := newTestInquiry(t, userID)
			conversation := rt.StreamID(i.ID().String())

			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return([]string{"s1", "s2"}, nil)
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			for _, subject := range []string{"s1", "s2"} {
				d.revoker.EXPECT().Revoke(gomock.Any(), subject, conversation).Return(nil)
				d.revoker.EXPECT().Revoke(gomock.Any(), subject, feed).Return(nil)
			}

			require.NoError(t, u.RevokeStreamAccess(context.Background(), userID))
		})

		t.Run("会話が無ければfeedだけを失効させる", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)

			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return([]string{"s1"}, nil)
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s1", feed).Return(nil)

			require.NoError(t, u.RevokeStreamAccess(context.Background(), userID))
		})

		t.Run("subjectが無ければ何も失効させず成功する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)

			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return(nil, nil)
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(newTestInquiry(t, userID), nil)

			require.NoError(t, u.RevokeStreamAccess(context.Background(), userID))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("subjectを引けなければ失効を試みずエラーを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return(nil, apperror.ErrUnavailable)

			require.ErrorIs(t, u.RevokeStreamAccess(context.Background(), userID), apperror.ErrUnavailable)
		})

		t.Run("会話を引けなくてもfeedは失効させ、会話の失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)

			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return([]string{"s1"}, nil)
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrUnavailable)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s1", feed).Return(nil)

			require.ErrorIs(t, u.RevokeStreamAccess(context.Background(), userID), apperror.ErrUnavailable)
		})

		t.Run("会話の失効だけが失敗しても残りを試し、その失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			i := newTestInquiry(t, userID)
			conversation := rt.StreamID(i.ID().String())

			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return([]string{"s1", "s2"}, nil)
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s1", conversation).Return(apperror.ErrUnavailable)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s1", feed).Return(nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s2", conversation).Return(nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s2", feed).Return(nil)

			require.ErrorIs(t, u.RevokeStreamAccess(context.Background(), userID), apperror.ErrUnavailable)
		})

		t.Run("途中の失効が失敗しても残りを試し、すべての失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestRevocation(t)
			i := newTestInquiry(t, userID)
			conversation := rt.StreamID(i.ID().String())
			errFirst, errSecond := xerrors.New("first"), xerrors.New("second")

			d.subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), userID).Return([]string{"s1", "s2"}, nil)
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s1", feed).Return(errFirst)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s1", conversation).Return(nil)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s2", feed).Return(errSecond)
			d.revoker.EXPECT().Revoke(gomock.Any(), "s2", conversation).Return(nil)

			err := u.RevokeStreamAccess(context.Background(), userID)

			require.ErrorIs(t, err, errFirst)
			require.ErrorIs(t, err, errSecond)
		})
	})
}

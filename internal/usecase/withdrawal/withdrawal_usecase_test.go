package withdrawal

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	mock_inquiry "go-boilerplate/internal/usecase/inquiry/mock"
	"go-boilerplate/internal/usecase/user"
	mock_user "go-boilerplate/internal/usecase/user/mock"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
)

// deps は、テストで差し替える依存の束です。
type deps struct {
	users      *mock_user.MockUsecase
	archive    *mock_user.MockArchiveUsecase
	revocation *mock_inquiry.MockRevocationUsecase
}

func newDeps(t *testing.T) deps {
	t.Helper()
	ctrl := gomock.NewController(t)
	return deps{
		users:      mock_user.NewMockUsecase(ctrl),
		archive:    mock_user.NewMockArchiveUsecase(ctrl),
		revocation: mock_inquiry.NewMockRevocationUsecase(ctrl),
	}
}

func newTestUsecase(t *testing.T, d deps, logger logging.Logger) Usecase {
	t.Helper()
	return New(d.users, d.archive, d.revocation, logger, observability.NewNoopTracerFactory(t))
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を保持したユースケースを生成する", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			logger := logging.NewTestLogger(t)
			tf := observability.NewNoopTracerFactory(t)

			expected := &usecase{
				users: d.users, archive: d.archive, revocation: d.revocation, logging: logger, tracer: tf.Usecase(),
			}
			assert.Equal(t, expected, New(d.users, d.archive, d.revocation, logger, tf))
		})
	})
}

func Test_usecase_Withdraw(t *testing.T) {
	t.Parallel()

	id := uuidtestkit.NewTestFromSalt(t, "withdrawn")
	authn, err := authbd.New("operator", authbd.IssuerMock, nil, nil)
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会が成立してから、操作者ではなく対象のユーザーを失効させる", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			gomock.InOrder(
				d.users.EXPECT().DeleteUser(gomock.Any(), authn, id).Return(nil),
				d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).Return(nil),
			)

			require.NoError(t, newTestUsecase(t, d, logging.NewTestLogger(t)).Withdraw(context.Background(), authn, id))
		})

		t.Run("失効が失敗しても退会は成功し、対象のユーザーと原因を記録する", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			d.users.EXPECT().DeleteUser(gomock.Any(), authn, id).Return(nil)
			d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).Return(apperror.ErrUnavailable)
			logger, logs := logging.NewObservedTestLogger(t)

			require.NoError(t, newTestUsecase(t, d, logger).Withdraw(context.Background(), authn, id))

			entries := logs.All()
			require.Len(t, entries, 1)
			assert.Equal(t, "error", entries[0].Level.String())
			fields := entries[0].ContextMap()
			assert.Equal(t, id.String(), fields["user_id"])
			assert.Contains(t, fields["error"], apperror.ErrUnavailable.Error())
		})

		t.Run("退会の成立後に要求が取り消されても失効は続ける", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			ctx, cancel := context.WithCancel(context.Background())
			d.users.EXPECT().DeleteUser(gomock.Any(), authn, id).DoAndReturn(
				func(context.Context, *authbd.Authn, uuid.UUID) error {
					cancel()
					return nil
				},
			)
			d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).DoAndReturn(
				func(ctx context.Context, _ uuid.UUID) error { return ctx.Err() },
			)
			logger, logs := logging.NewObservedTestLogger(t)

			require.NoError(t, newTestUsecase(t, d, logger).Withdraw(ctx, authn, id))
			assert.Empty(t, logs.All())
		})

		t.Run("失効が終わらなくても5秒で打ち切り、退会は成功する", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				d := newDeps(t)
				d.users.EXPECT().DeleteUser(gomock.Any(), authn, id).Return(nil)
				d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).DoAndReturn(
					func(ctx context.Context, _ uuid.UUID) error {
						<-ctx.Done()
						return ctx.Err()
					},
				)
				start := time.Now()

				require.NoError(t, newTestUsecase(t, d, logging.NewTestLogger(t)).Withdraw(context.Background(), authn, id))
				assert.Equal(t, 5*time.Second, time.Since(start))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会が拒否されたら失効させず、そのエラーを返す", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			d.users.EXPECT().DeleteUser(gomock.Any(), authn, id).Return(apperror.ErrConflict)

			err := newTestUsecase(t, d, logging.NewTestLogger(t)).Withdraw(context.Background(), authn, id)

			require.ErrorIs(t, err, apperror.ErrConflict)
		})
	})
}

func Test_usecase_CompleteWithdrawal(t *testing.T) {
	t.Parallel()

	id := uuidtestkit.NewTestFromSalt(t, "withdrawn")
	payload := []byte(`{"userId":"` + id.String() + `"}`)
	params := CompleteWithdrawalParams{UserID: id.String(), Payload: payload}
	archived := user.ArchiveWithdrawalParams{UserID: id.String(), Payload: payload}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効と証跡の保存の両方を行う", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).Return(nil)
			d.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), archived).Return("path", nil)

			require.NoError(t, newTestUsecase(t, d, logging.NewTestLogger(t)).CompleteWithdrawal(context.Background(), params))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効が失敗しても証跡を保存し、失効の失敗を返す", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).Return(apperror.ErrUnavailable)
			d.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), archived).Return("path", nil)

			err := newTestUsecase(t, d, logging.NewTestLogger(t)).CompleteWithdrawal(context.Background(), params)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("証跡の保存が失敗しても失効させ、保存の失敗を返す", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).Return(nil)
			d.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), archived).Return("", apperror.ErrUnavailable)

			err := newTestUsecase(t, d, logging.NewTestLogger(t)).CompleteWithdrawal(context.Background(), params)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("両方が失敗したら、どちらの原因も返し、入力の不正とは区別できる", func(t *testing.T) {
			t.Parallel()
			d := newDeps(t)
			d.revocation.EXPECT().RevokeStreamAccess(gomock.Any(), id).Return(apperror.ErrUnavailable)
			d.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), archived).Return("", apperror.ErrValidation)

			err := newTestUsecase(t, d, logging.NewTestLogger(t)).CompleteWithdrawal(context.Background(), params)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, apperror.ErrValidation)
			assert.NotErrorIs(t, err, ErrInvalidWithdrawal)
		})

		t.Run("UserIDがUUIDでなければ何も行わずErrInvalidWithdrawalを返す", func(t *testing.T) {
			t.Parallel()

			err := newTestUsecase(t, newDeps(t), logging.NewTestLogger(t)).CompleteWithdrawal(
				context.Background(), CompleteWithdrawalParams{UserID: "../other", Payload: payload},
			)

			require.ErrorIs(t, err, ErrInvalidWithdrawal)
			require.ErrorIs(t, err, apperror.ErrValidation)
		})

		t.Run("Payloadが空なら何も行わずErrInvalidWithdrawalを返す", func(t *testing.T) {
			t.Parallel()

			err := newTestUsecase(t, newDeps(t), logging.NewTestLogger(t)).CompleteWithdrawal(
				context.Background(), CompleteWithdrawalParams{UserID: id.String()},
			)

			require.ErrorIs(t, err, ErrInvalidWithdrawal)
		})
	})
}

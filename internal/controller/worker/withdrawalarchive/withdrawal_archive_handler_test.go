package withdrawalarchive

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	workerbd "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/internal/usecase/withdrawal"
	mock_withdrawal "go-boilerplate/internal/usecase/withdrawal/mock"
	"go-boilerplate/pkg/xerrors"
)

// testWithdrawnUserID は、退会イベント payload に載るユーザー ID です。
const testWithdrawnUserID = "3f2504e0-4f89-11d3-9a0c-0305e82c3301"

// newHandlerUnderTest は、mock を差した Handler を生成します。
func newHandlerUnderTest(t *testing.T) (*handler, *mock_withdrawal.MockUsecase) {
	t.Helper()

	wd := mock_withdrawal.NewMockUsecase(gomock.NewController(t))
	return newHandler(wd, observability.NewNoopTracerFactory(t), logging.NewTestLogger(t)), wd
}

// withdrawnMessage は、退会イベントとして届くメッセージを組み立てます。
func withdrawnMessage(body string) workerbd.Message {
	return workerbd.Message{
		ID:         "broker-message-id",
		Body:       []byte(body),
		Attributes: map[string]string{workerbd.AttrEventType: "user.withdrawn.v1"},
	}
}

func Test_newHandler(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ユースケースと計装から Handler を生成する", func(t *testing.T) {
			t.Parallel()

			got, wd := newHandlerUnderTest(t)

			require.NotNil(t, got)
			assert.Same(t, wd, got.withdrawal)
		})
	})
}

func Test_handler_Handle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会イベントのユーザーと payload をそのまま後始末へ渡す", func(t *testing.T) {
			t.Parallel()

			h, wd := newHandlerUnderTest(t)
			const body = `{"userId":"` + testWithdrawnUserID + `","deletedAt":"2026-07-29T12:00:00Z"}`
			wd.EXPECT().
				CompleteWithdrawal(gomock.Any(), withdrawal.CompleteWithdrawalParams{
					UserID:  testWithdrawnUserID,
					Payload: []byte(body),
				}).
				Return(nil)

			err := h.Handle(t.Context(), withdrawnMessage(body))

			require.NoError(t, err)
		})

		t.Run("種別が異なるメッセージは後始末をせず成功を返す", func(t *testing.T) {
			t.Parallel()
			h, _ := newHandlerUnderTest(t)
			m := withdrawnMessage(`{"purchaseId":"p1"}`)
			m.Attributes[workerbd.AttrEventType] = "purchase.created.v1"

			err := h.Handle(t.Context(), m)

			require.NoError(t, err)
		})

		t.Run("種別属性が無いメッセージは後始末をせず成功を返す", func(t *testing.T) {
			t.Parallel()
			h, _ := newHandlerUnderTest(t)
			m := withdrawnMessage(`{"userId":"` + testWithdrawnUserID + `"}`)
			m.Attributes = nil

			err := h.Handle(t.Context(), m)

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("復元できない payload を Permanent として分類する", func(t *testing.T) {
			t.Parallel()

			h, _ := newHandlerUnderTest(t)

			err := h.Handle(t.Context(), withdrawnMessage("not-json"))

			require.ErrorIs(t, err, apperror.ErrPermanent)
		})

		t.Run("不正な入力による失敗を Permanent として分類する", func(t *testing.T) {
			t.Parallel()
			h, wd := newHandlerUnderTest(t)
			wd.EXPECT().
				CompleteWithdrawal(gomock.Any(), gomock.Any()).
				Return(xerrors.Wrap(withdrawal.ErrInvalidWithdrawal, "user id must be a uuid"))

			err := h.Handle(t.Context(), withdrawnMessage(`{"userId":"not-a-uuid"}`))

			require.ErrorIs(t, err, apperror.ErrPermanent)
		})

		t.Run("後始末の一時失敗は分類せずそのまま返す", func(t *testing.T) {
			t.Parallel()
			h, wd := newHandlerUnderTest(t)
			wd.EXPECT().
				CompleteWithdrawal(gomock.Any(), gomock.Any()).
				Return(xerrors.Wrap(apperror.ErrUnavailable, "storage down"))

			err := h.Handle(t.Context(), withdrawnMessage(`{"userId":"`+testWithdrawnUserID+`"}`))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrPermanent)
			require.NotErrorIs(t, err, apperror.ErrFatal)
		})

		t.Run("保存側の入力不正と失効の一時失敗が混ざったら再配送を優先する", func(t *testing.T) {
			t.Parallel()
			h, wd := newHandlerUnderTest(t)
			wd.EXPECT().
				CompleteWithdrawal(gomock.Any(), gomock.Any()).
				Return(xerrors.Join(
					xerrors.Wrap(apperror.ErrUnavailable, "ticket store down"),
					xerrors.Wrap(apperror.ErrValidation, "rejected by archive"),
				))

			err := h.Handle(t.Context(), withdrawnMessage(`{"userId":"`+testWithdrawnUserID+`"}`))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, apperror.ErrValidation)
			require.NotErrorIs(t, err, apperror.ErrPermanent)
			require.NotErrorIs(t, err, apperror.ErrFatal)
		})

		t.Run("入力の不正と示されない ErrValidation は分類せずそのまま返す", func(t *testing.T) {
			t.Parallel()
			h, wd := newHandlerUnderTest(t)
			wd.EXPECT().
				CompleteWithdrawal(gomock.Any(), gomock.Any()).
				Return(xerrors.Wrap(apperror.ErrValidation, "rejected by archive"))

			err := h.Handle(t.Context(), withdrawnMessage(`{"userId":"`+testWithdrawnUserID+`"}`))

			require.ErrorIs(t, err, apperror.ErrValidation)
			require.NotErrorIs(t, err, apperror.ErrPermanent)
			require.NotErrorIs(t, err, apperror.ErrFatal)
		})
	})
}

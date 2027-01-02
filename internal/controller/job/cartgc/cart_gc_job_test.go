package cartgc

import (
	"context"
	"testing"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	mock_cart "go-boilerplate/internal/usecase/cart/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNew(t *testing.T) {
	t.Parallel()

	uc := mock_cart.NewMockUsecase(gomock.NewController(t))

	require.NotNil(t, New(logging.NewTestLogger(t), observability.NewNoopTracerFactory(t), uc))
}

func Test_jobImpl_Name(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "cart-gc", (&jobImpl{}).Name())
}

func Test_jobImpl_Execute(t *testing.T) {
	t.Parallel()

	tracer := observability.NewNoopTracerFactory(t).Controller()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フラグ無しは0をusecaseへ渡し、既定の件数に任せる", func(t *testing.T) {
			t.Parallel()

			uc := mock_cart.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().PurgeExpired(gomock.Any(), int32(0)).Return(0, nil)

			job := &jobImpl{logging: logging.NewTestLogger(t), tracer: tracer, usecase: uc}
			require.NoError(t, job.Execute(t.Context(), nil))
		})

		t.Run("--batch-sizeの件数をusecaseへ渡し、削除件数を結果ログへ出力する", func(t *testing.T) {
			t.Parallel()

			uc := mock_cart.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().PurgeExpired(gomock.Any(), int32(100)).Return(7, nil)

			log, logs := logging.NewObservedTestLogger(t)
			job := &jobImpl{logging: log, tracer: tracer, usecase: uc}
			require.NoError(t, job.Execute(t.Context(), []string{"--batch-size=100"}))

			entries := logs.All()
			require.Len(t, entries, 1)
			assert.Equal(t, "info", entries[0].Level.String())
			assert.Equal(t, resultMessage, entries[0].Message)
			assert.Equal(t, int64(7), entries[0].ContextMap()[logging.JobResultKey])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正なフラグは、掃除せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			uc := mock_cart.NewMockUsecase(gomock.NewController(t))

			job := &jobImpl{logging: logging.NewTestLogger(t), tracer: tracer, usecase: uc}
			require.EqualError(t, job.Execute(t.Context(), []string{"--bad"}), "--bad: unknown flag")
		})

		t.Run("掃除の途中で取り消されたら、確定した件数をログへ出力してからエラーを返す", func(t *testing.T) {
			t.Parallel()

			uc := mock_cart.NewMockUsecase(gomock.NewController(t))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			uc.EXPECT().PurgeExpired(gomock.Any(), int32(0)).
				DoAndReturn(func(ctx context.Context, _ int32) (int, error) {
					cancel()
					return 5, ctx.Err()
				})

			log, logs := logging.NewObservedTestLogger(t)
			job := &jobImpl{logging: log, tracer: tracer, usecase: uc}
			require.ErrorIs(t, job.Execute(ctx, nil), context.Canceled)

			entries := logs.All()
			require.Len(t, entries, 1)
			assert.Equal(t, "warn", entries[0].Level.String())
			assert.Equal(t, abortedMessage, entries[0].Message)
			assert.Equal(t, int64(5), entries[0].ContextMap()[logging.JobResultKey])
		})
	})
}

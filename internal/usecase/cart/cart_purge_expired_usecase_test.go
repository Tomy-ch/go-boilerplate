package cart

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	mock_cart "go-boilerplate/internal/domain/cart/mock"
	mock_product "go-boilerplate/internal/domain/product/mock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_usecase_PurgeExpired(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)

	// newPurge は、バッチごとの削除件数を順に返す Repository を持つユースケースを組み立てます。
	// 時計は 1 回しか読めず、どのバッチも同じ時刻と batchSize で呼ばれることを確かめます。
	// lastErr が nil でなければ、deleted を返し終えた次のバッチがそのエラーで失敗します。
	newPurge := func(t *testing.T, batchSize int32, lastErr error, deleted ...int) *usecase {
		t.Helper()
		ctrl := gomock.NewController(t)
		cartRepo := mock_cart.NewMockRepository(ctrl)
		calls := make([]any, 0, len(deleted)+1)
		for _, n := range deleted {
			calls = append(calls, cartRepo.EXPECT().DeleteExpired(gomock.Any(), now, batchSize).Return(n, nil))
		}
		if lastErr != nil {
			calls = append(calls, cartRepo.EXPECT().DeleteExpired(gomock.Any(), now, batchSize).Return(0, lastErr))
		}
		gomock.InOrder(calls...)

		clk := mock_clock.NewMockClock(ctrl)
		clk.EXPECT().Now().Return(now).Times(1)

		u := newTestUsecase(t, cartRepo, mock_product.NewMockRepository(ctrl))
		u.clock = clk
		return u
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れが無ければ1回で終わり0件を返す", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, 2, nil, 0).PurgeExpired(t.Context(), 2)

			require.NoError(t, err)
			assert.Equal(t, 0, total)
		})

		t.Run("1バッチに満たなければ1回で終わる", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, 2, nil, 1).PurgeExpired(t.Context(), 2)

			require.NoError(t, err)
			assert.Equal(t, 1, total)
		})

		t.Run("ちょうど1バッチなら次のバッチが0件であることを確かめて終わる", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, 2, nil, 2, 0).PurgeExpired(t.Context(), 2)

			require.NoError(t, err)
			assert.Equal(t, 2, total)
		})

		t.Run("複数のバッチを同じ時刻で消し、合計を返す", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, 2, nil, 2, 2, 1).PurgeExpired(t.Context(), 2)

			require.NoError(t, err)
			assert.Equal(t, 5, total)
		})

		t.Run("batchSizeが0なら既定値を使う", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, DefaultPurgeBatchSize, nil, 1).PurgeExpired(t.Context(), 0)

			require.NoError(t, err)
			assert.Equal(t, 1, total)
		})

		t.Run("batchSizeが負なら既定値を使う", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, DefaultPurgeBatchSize, nil, 1).PurgeExpired(t.Context(), -1)

			require.NoError(t, err)
			assert.Equal(t, 1, total)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で失敗したら再試行せず、確定した件数とエラーを返す", func(t *testing.T) {
			t.Parallel()

			total, err := newPurge(t, 2, apperror.ErrUnavailable, 2, 2).PurgeExpired(t.Context(), 2)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, 4, total)
		})

		t.Run("途中で取り消されたら、確定した件数と取り消しのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctrl := gomock.NewController(t)
			cartRepo := mock_cart.NewMockRepository(ctrl)
			gomock.InOrder(
				cartRepo.EXPECT().DeleteExpired(gomock.Any(), now, int32(2)).
					DoAndReturn(func(context.Context, time.Time, int32) (int, error) {
						cancel()
						return 2, nil
					}),
				cartRepo.EXPECT().DeleteExpired(gomock.Any(), now, int32(2)).
					DoAndReturn(func(ctx context.Context, _ time.Time, _ int32) (int, error) {
						return 0, ctx.Err()
					}),
			)
			u := newTestUsecase(t, cartRepo, mock_product.NewMockRepository(ctrl))
			u.clock = clocktestkit.NewMockClock(t, now)

			total, err := u.PurgeExpired(ctx, 2)

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 2, total)
		})
	})
}

package purchase

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newDetailRow(t *testing.T, salt string, purchaseID uuid.UUID, unitPrice decimal.Decimal) *model.PurchaseDetail {
	t.Helper()
	return &model.PurchaseDetail{
		ID:         uuidtestkit.NewTestFromSalt(t, salt),
		PurchaseID: purchaseID,
		ProductID:  uuidtestkit.NewTestFromSalt(t, salt+"_product"),
		Quantity:   2,
		UnitPrice:  unitPrice,
	}
}

func Test_rowToPurchaseDetail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("永続化行の各項目を明細の値オブジェクトへ写す", func(t *testing.T) {
			t.Parallel()

			purchaseID := uuidtestkit.NewTestFromSalt(t, "map_purchase")
			row := newDetailRow(t, "map_detail", purchaseID, decimaltestkit.MustParse(t, "19.99"))

			actual, err := rowToPurchaseDetail(row)
			require.NoError(t, err)

			assert.Equal(t, row.ID, actual.ID())
			assert.Equal(t, row.ProductID, actual.ProductID())
			assert.Equal(t, 2, actual.Quantity())
			assert.Equal(t, "19.99", actual.UnitPrice().String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単価が価格として不正な場合、再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			purchaseID := uuidtestkit.NewTestFromSalt(t, "map_invalid_purchase")
			row := newDetailRow(t, "map_invalid", purchaseID, decimaltestkit.MustParse(t, "-1"))

			_, err := rowToPurchaseDetail(row)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_rowToPurchase(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	newRow := func(t *testing.T, detail *model.PurchaseDetail) *model.Purchase {
		t.Helper()
		return &model.Purchase{
			ID:             detail.PurchaseID,
			Code:           "row-code",
			UserID:         uuidtestkit.NewTestFromSalt(t, "row_user"),
			StatusID:       uuidtestkit.NewTestFromSalt(t, "row_status"),
			SubtotalAmount: 1001,
			TaxAmount:      102,
			ShippingFee:    53,
			TotalAmount:    1156,
			OrderedAt:      at,
			PaidAt:         new(at.Add(time.Hour)),
			CreatedAt:      at.Add(5 * time.Hour),
			UpdatedAt:      at.Add(6 * time.Hour),
			Status:         &model.PurchaseStatus{Code: 7},
			Details:        []*model.PurchaseDetail{detail},
		}
	}
	newWant := func(t *testing.T, detail *model.PurchaseDetail) purchaseSnapshot {
		t.Helper()
		return purchaseSnapshot{
			ID:             detail.PurchaseID,
			Code:           "row-code",
			UserID:         uuidtestkit.NewTestFromSalt(t, "row_user"),
			StatusID:       uuidtestkit.NewTestFromSalt(t, "row_status"),
			StatusCode:     7,
			SubtotalAmount: 1001,
			TaxAmount:      102,
			ShippingFee:    53,
			TotalAmount:    1156,
			Details: []storedDetail{{
				ID:        detail.ID,
				ProductID: detail.ProductID,
				Quantity:  int(detail.Quantity),
				UnitPrice: detail.UnitPrice.String(),
			}},
			OrderedAt: at,
			PaidAt:    new(at.Add(time.Hour)),
		}
	}
	newDetail := func(t *testing.T) *model.PurchaseDetail {
		t.Helper()
		id := uuidtestkit.NewTestFromSalt(t, "row_purchase")
		return newDetailRow(t, "row_detail", id, decimaltestkit.MustParse(t, "1.25"))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("支払い済みの購入の各項目を写し、クーポンが無ければnilにする", func(t *testing.T) {
			t.Parallel()

			detail := newDetail(t)

			got, err := rowToPurchase(newRow(t, detail))

			require.NoError(t, err)
			assert.Equal(t, newWant(t, detail), snapshotPurchase(got))
		})

		t.Run("配達済みの購入の発送日時と配達日時とクーポンを写す", func(t *testing.T) {
			t.Parallel()

			detail := newDetail(t)
			couponID := uuidtestkit.NewTestFromSalt(t, "row_coupon")
			row, want := newRow(t, detail), newWant(t, detail)
			row.Status.Code, want.StatusCode = 9, 9
			row.ShippedAt, want.ShippedAt = new(at.Add(3*time.Hour)), new(at.Add(3*time.Hour))
			row.DeliveredAt, want.DeliveredAt = new(at.Add(4*time.Hour)), new(at.Add(4*time.Hour))
			row.CouponID, want.CouponID = &couponID, &couponID
			row.DiscountAmount, want.DiscountAmount = 77, 77

			got, err := rowToPurchase(row)

			require.NoError(t, err)
			assert.Equal(t, want, snapshotPurchase(got))
		})

		t.Run("キャンセル済みの購入のキャンセル日時を写す", func(t *testing.T) {
			t.Parallel()

			detail := newDetail(t)
			row, want := newRow(t, detail), newWant(t, detail)
			row.Status.Code, want.StatusCode = 6, 6
			row.CanceledAt, want.CanceledAt = new(at.Add(2*time.Hour)), new(at.Add(2*time.Hour))

			got, err := rowToPurchase(row)

			require.NoError(t, err)
			assert.Equal(t, want, snapshotPurchase(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("状態の関連が無ければErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			row := newRow(t, newDetail(t))
			row.Status = nil
			got, err := rowToPurchase(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, got)
		})

		t.Run("明細が無く再構築できない場合はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			row := newRow(t, newDetail(t))
			row.Details = nil
			got, err := rowToPurchase(row)

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("関連明細の単価が不正な場合はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			detail := newDetail(t)
			detail.UnitPrice = decimal.FromInt(-1)
			got, err := rowToPurchase(newRow(t, detail))

			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, got)
		})
	})
}

func Test_rowsToStatuses(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得順のままドメインの値へ写す", func(t *testing.T) {
			t.Parallel()

			got, err := rowsToStatuses([]*model.PurchaseStatus{{Code: 8}, {Code: 1}})

			require.NoError(t, err)
			assert.Equal(t, []purchase.Status{purchase.StatusShipped, purchase.StatusUnprocessed}, got)
		})

		t.Run("行が無ければnilでない空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := rowsToStatuses(nil)

			require.NoError(t, err)
			assert.Equal(t, []purchase.Status{}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ドメインの知らないcodeはErrInvalidStatusIDを返す", func(t *testing.T) {
			t.Parallel()

			got, err := rowsToStatuses([]*model.PurchaseStatus{{Code: 1}, {Code: unknownStatusCode}})

			assert.Nil(t, got)
			require.ErrorIs(t, err, purchase.ErrInvalidStatusID)
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0は通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(t.Context(), 0))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(t.Context(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもctxが取り消し済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, checkLimit(ctx, -1), apperror.ErrCanceled)
		})

		t.Run("負数でもctxが期限切れならErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			defer cancel()

			require.ErrorIs(t, checkLimit(ctx, -1), apperror.ErrUnavailable)
		})
	})
}

package purchase

import (
	"testing"

	domainpurchase "go-boilerplate/internal/domain/purchase"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_toPurchaseDetailViews(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数の明細を、順序を保って商品 ID・数量・単価へ写す", func(t *testing.T) {
			t.Parallel()

			firstProductID := uuidtestkit.NewTestFromSalt(t, "views_first_product")
			secondProductID := uuidtestkit.NewTestFromSalt(t, "views_second_product")
			details := []domainpurchase.PurchaseDetail{
				domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "views_first"), domainpurchase.PurchaseDetailAttributes{
					ProductID: firstProductID,
					Quantity:  2,
					UnitPrice: mustPrice(t, "800"),
				}),
				domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "views_second"), domainpurchase.PurchaseDetailAttributes{
					ProductID: secondProductID,
					Quantity:  5,
					UnitPrice: mustPrice(t, "12.34"),
				}),
			}

			views := toPurchaseDetailViews(details)

			require.Len(t, views, 2)
			assert.Equal(t, firstProductID, views[0].ProductID)
			assert.Equal(t, 2, views[0].Quantity)
			assert.Equal(t, "800", views[0].UnitPrice.String())
			assert.Equal(t, secondProductID, views[1].ProductID)
			assert.Equal(t, 5, views[1].Quantity)
			assert.Equal(t, "12.34", views[1].UnitPrice.String())
		})

		t.Run("明細が無い場合、nil ではなく空の配列を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []PurchaseDetailView{}, toPurchaseDetailViews(nil))
		})
	})
}

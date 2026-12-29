package cart

import (
	"testing"
	"time"

	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/pkg/decimal"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEvalPrice(t *testing.T, amount string) money.Price {
	t.Helper()
	d, err := decimal.Parse(amount)
	require.NoError(t, err)
	p, err := money.NewPrice(d)
	require.NoError(t, err)
	return p
}

func newEvalItem(t *testing.T, salt string, quantity int, lastSeen *money.Price) CartItem {
	t.Helper()
	return NewCartItem(uuidtestkit.NewTestFromSalt(t, salt), CartItemAttributes{
		ProductID:     uuidtestkit.NewTestFromSalt(t, salt+"_product"),
		Quantity:      quantity,
		AddedAt:       time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		LastSeenPrice: lastSeen,
	})
}

func newEvalSnapshot(t *testing.T, amount string, stock int, published bool) *ProductSnapshot {
	t.Helper()
	s := NewProductSnapshot(ProductSnapshotAttributes{
		Quantity:  stock,
		Price:     newEvalPrice(t, amount),
		Published: published,
	})
	return &s
}

func newDiscontinuedEvalSnapshot(t *testing.T, amount string, stock int) *ProductSnapshot {
	t.Helper()
	s := NewProductSnapshot(ProductSnapshotAttributes{
		Quantity:     stock,
		Price:        newEvalPrice(t, amount),
		Published:    false,
		Discontinued: true,
	})
	return &s
}

func TestNewProductSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測した値をそのまま保持する", func(t *testing.T) {
			t.Parallel()

			price := newEvalPrice(t, "19.99")

			actual := NewProductSnapshot(ProductSnapshotAttributes{Quantity: 5, Price: price, Published: true})

			assert.Equal(t, price, actual.Price())
		})
	})
}

func TestProductSnapshot_Price(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測した単価を返す", func(t *testing.T) {
			t.Parallel()

			snapshot := NewProductSnapshot(ProductSnapshotAttributes{
				Quantity:  1,
				Price:     newEvalPrice(t, "19.99"),
				Published: true,
			})

			assert.Equal(t, "19.99", snapshot.Price().String())
		})
	})
}

func TestEvaluation_Issues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("立った issue を返す", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_issues", 1, nil).Evaluate(nil)

			assert.Equal(t, []Issue{IssueNotFound}, actual.Issues())
		})

		t.Run("問題が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_issues_ok", 1, nil).Evaluate(newEvalSnapshot(t, "10.00", 5, true))

			assert.Empty(t, actual.Issues())
		})

		t.Run("問題が無くても nil ではない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_issues_non_nil", 1, nil).Evaluate(newEvalSnapshot(t, "10.00", 5, true))

			// nil はゼロ値（未突き合わせ）の印なので、突き合わせ済みなら必ず非 nil になる。
			assert.NotNil(t, actual.Issues())
		})

		t.Run("戻り値を書き換えても内部状態は変わらない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_issues_immutable", 1, nil).Evaluate(nil)

			got := actual.Issues()
			got[0] = IssueOutOfStock

			assert.Equal(t, []Issue{IssueNotFound}, actual.Issues())
		})
	})
}

func TestEvaluation_AvailableQuantity(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在庫不足のときは今買える上限を返す", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_avail", 3, nil).Evaluate(newEvalSnapshot(t, "10.00", 1, true))

			require.NotNil(t, actual.AvailableQuantity())
			assert.Equal(t, 1, *actual.AvailableQuantity())
		})

		t.Run("在庫不足でなければ nil を返す", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_avail_none", 1, nil).Evaluate(newEvalSnapshot(t, "10.00", 5, true))

			assert.Nil(t, actual.AvailableQuantity())
		})

		t.Run("戻り値を書き換えても内部状態は変わらない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_avail_immutable", 3, nil).Evaluate(newEvalSnapshot(t, "10.00", 1, true))

			got := actual.AvailableQuantity()
			require.NotNil(t, got)
			*got = 999

			require.NotNil(t, actual.AvailableQuantity())
			assert.Equal(t, 1, *actual.AvailableQuantity())
		})
	})
}

func TestEvaluation_BlocksPurchase(t *testing.T) {
	t.Parallel()

	seen := newEvalPrice(t, "10.00")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("issue が立っていなければ妨げない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_no_issue", 1, nil).Evaluate(newEvalSnapshot(t, "10.00", 5, true))

			assert.False(t, actual.BlocksPurchase())
		})

		t.Run("値上がりだけなら妨げない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_block_up", 1, &seen).Evaluate(newEvalSnapshot(t, "12.00", 5, true))

			require.Equal(t, []Issue{IssuePriceIncreased}, actual.Issues())
			assert.False(t, actual.BlocksPurchase())
		})

		t.Run("値下がりだけなら妨げない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_block_down", 1, &seen).Evaluate(newEvalSnapshot(t, "9.00", 5, true))

			require.Equal(t, []Issue{IssuePriceDecreased}, actual.Issues())
			assert.False(t, actual.BlocksPurchase())
		})

		t.Run("値上がりと在庫不足が同時に立てば妨げる", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_block_both", 3, &seen).Evaluate(newEvalSnapshot(t, "12.00", 1, true))

			require.Equal(t, []Issue{IssueInsufficientStock, IssuePriceIncreased}, actual.Issues())
			assert.True(t, actual.BlocksPurchase())
		})

		t.Run("値下がりと在庫不足が同時に立てば妨げる", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "eval_block_both_down", 3, &seen).Evaluate(newEvalSnapshot(t, "9.00", 1, true))

			require.Equal(t, []Issue{IssueInsufficientStock, IssuePriceDecreased}, actual.Issues())
			assert.True(t, actual.BlocksPurchase())
		})

		t.Run("商品を引けなければ妨げる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, newEvalItem(t, "eval_block_missing", 1, nil).Evaluate(nil).BlocksPurchase())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("突き合わせていないゼロ値は妨げる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Evaluation{}.BlocksPurchase())
		})

		t.Run("価格の変化と一緒に知らない issue が立てば妨げる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Evaluation{issues: []Issue{IssuePriceIncreased, "unknown"}}.BlocksPurchase())
		})
	})
}

func TestCartItem_Evaluate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在庫も価格も問題なければ issue は立たない", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "19.99")

			actual := newEvalItem(t, "ev_ok", 2, &seen).Evaluate(newEvalSnapshot(t, "19.99", 5, true))

			assert.Empty(t, actual.Issues())
			assert.Nil(t, actual.AvailableQuantity())
		})

		t.Run("商品を引けない場合は notFound だけを立てる", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "19.99")

			// 在庫も価格も判定材料が無いため、他の issue は立てられない。
			actual := newEvalItem(t, "ev_notfound", 2, &seen).Evaluate(nil)

			assert.Equal(t, []Issue{IssueNotFound}, actual.Issues())
			assert.Nil(t, actual.AvailableQuantity())
		})

		t.Run("非公開の商品は unpublished を立てつつ在庫と価格も判定する", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "10.00")

			actual := newEvalItem(t, "ev_unpub", 2, &seen).Evaluate(newEvalSnapshot(t, "12.00", 0, false))

			assert.Equal(t, []Issue{IssueUnpublished, IssueOutOfStock, IssuePriceIncreased}, actual.Issues())
		})

		t.Run("廃番の商品は discontinued を立て unpublished を立てない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "ev_disc", 2, nil).Evaluate(newDiscontinuedEvalSnapshot(t, "12.00", 5))

			assert.Equal(t, []Issue{IssueDiscontinued}, actual.Issues())
		})

		t.Run("廃番の商品も在庫と価格は独立に判定する", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "10.00")

			actual := newEvalItem(t, "ev_disc_all", 2, &seen).Evaluate(newDiscontinuedEvalSnapshot(t, "12.00", 0))

			assert.Equal(t, []Issue{IssueDiscontinued, IssueOutOfStock, IssuePriceIncreased}, actual.Issues())
		})

		t.Run("在庫 0 は outOfStock のみで insufficientStock を立てない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "ev_oos", 3, nil).Evaluate(newEvalSnapshot(t, "10.00", 0, true))

			assert.Equal(t, []Issue{IssueOutOfStock}, actual.Issues())
			assert.Nil(t, actual.AvailableQuantity())
		})

		t.Run("在庫が数量に満たない場合は insufficientStock と購入可能上限を返す", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "ev_insufficient", 3, nil).Evaluate(newEvalSnapshot(t, "10.00", 1, true))

			assert.Equal(t, []Issue{IssueInsufficientStock}, actual.Issues())
			require.NotNil(t, actual.AvailableQuantity())
			assert.Equal(t, 1, *actual.AvailableQuantity())
		})

		t.Run("在庫が数量ちょうどの場合は在庫の issue を立てない", func(t *testing.T) {
			t.Parallel()

			actual := newEvalItem(t, "ev_exact", 3, nil).Evaluate(newEvalSnapshot(t, "10.00", 3, true))

			assert.Empty(t, actual.Issues())
		})

		t.Run("提示済み価格より高ければ priceIncreased を立てる", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "18.00")

			actual := newEvalItem(t, "ev_up", 1, &seen).Evaluate(newEvalSnapshot(t, "20.00", 5, true))

			assert.Equal(t, []Issue{IssuePriceIncreased}, actual.Issues())
		})

		t.Run("提示済み価格より安ければ priceDecreased を立てる", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "20.00")

			actual := newEvalItem(t, "ev_down", 1, &seen).Evaluate(newEvalSnapshot(t, "18.00", 5, true))

			assert.Equal(t, []Issue{IssuePriceDecreased}, actual.Issues())
		})

		t.Run("提示済み価格と同額なら価格の issue を立てない", func(t *testing.T) {
			t.Parallel()

			seen := newEvalPrice(t, "20.00")

			actual := newEvalItem(t, "ev_same", 1, &seen).Evaluate(newEvalSnapshot(t, "20.00", 5, true))

			assert.Empty(t, actual.Issues())
		})

		t.Run("初回表示は価格差を判定しない", func(t *testing.T) {
			t.Parallel()

			// 比較の基準が無い状態で「値上がり」と言えないため、提示済み価格が無ければ判定しない。
			actual := newEvalItem(t, "ev_first", 1, nil).Evaluate(newEvalSnapshot(t, "999.00", 5, true))

			assert.Empty(t, actual.Issues())
		})
	})
}

func TestIssue_blocksPurchase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("価格の変化は妨げない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, IssuePriceIncreased.blocksPurchase())
			assert.False(t, IssuePriceDecreased.blocksPurchase())
		})

		t.Run("商品の不在と公開状態と在庫の issue は妨げる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, IssueNotFound.blocksPurchase())
			assert.True(t, IssueUnpublished.blocksPurchase())
			assert.True(t, IssueDiscontinued.blocksPurchase())
			assert.True(t, IssueOutOfStock.blocksPurchase())
			assert.True(t, IssueInsufficientStock.blocksPurchase())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない issue は妨げる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Issue("unknown").blocksPurchase())
		})
	})
}

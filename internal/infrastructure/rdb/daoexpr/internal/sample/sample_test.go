package sample

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRow_TableName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列と同じ表の名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "samples", (&Row{}).TableName())
		})
	})
}

func TestCreate(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表は、作ったトランザクションの中にだけある", func(t *testing.T) {
			t.Parallel()

			for range 2 {
				txm.WithinTx(func(ctx context.Context) {
					Create(ctx, t, testDB, Row{ID: 1, Name: "a"})
					assert.Equal(t, []int64{1}, Find(ctx, t, testDB, Name.Eq("a")))
				})
			}
		})
	})
}

func TestFind(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDが0の行も、そのIDで入る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 0, Name: "a"}, Row{ID: 1, Name: "a"})
				assert.Equal(t, []int64{0, 1}, Find(ctx, t, testDB, Name.Eq("a")))
			})
		})

		t.Run("条件に合う行のIDだけを、小さい順に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 3, Name: "a"}, Row{ID: 2, Name: "b"}, Row{ID: 1, Name: "a"})
				assert.Equal(t, []int64{1, 3}, Find(ctx, t, testDB, Name.Eq("a")))
				assert.Equal(t, []int64{1, 2, 3}, Find(ctx, t, testDB, Ref.IsNull()))
			})
		})
	})
}

func TestBind(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無くても、文の引数を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []any{"a"}, Bind(t.Context(), t, testDB, Name.Eq("a")))
		})
	})
}

func Test_where(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見本の表に条件を付け、エラーの無い問い合わせを返す", func(t *testing.T) {
			t.Parallel()

			got := where(t.Context(), t, testDB, Name.Eq("a"))
			require.NoError(t, got.Error)
			assert.Contains(t, got.Statement.Clauses, "WHERE")
		})
	})
}

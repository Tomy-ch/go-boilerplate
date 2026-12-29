package daoexpr

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInsertByColumn(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULLのある行と無い行を混ぜても、行ごとの値のまま登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a"})
				ref, err := uuid.New()
				require.NoError(t, err)
				amount, price := int64(7), decimaltestkit.MustParse(t, "0.15")
				rows := []sample.Row{{ID: 2}, {ID: 3, Ref: &ref, Amount: &amount, Price: &price}, {ID: 4, Amount: &amount}}
				require.NoError(t, sample.InsertColumns(ctx, testDB, InsertByColumn(), rows, "id", "ref", "amount", "price"))
				assert.Equal(t, append([]sample.Row{{ID: 1, Name: "a"}}, rows...), sample.Rows(ctx, t, testDB))
			})
		})
	})
}

func Test_byColumn_Name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Genが断るVALUESと違う名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "INSERT BY COLUMN", byColumn{}.Name())
		})
	})
}

func Test_byColumn_MergeClause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された句に触らない", func(t *testing.T) {
			t.Parallel()

			assert.NotPanics(t, func() { byColumn{}.MergeClause(nil) })
		})
	})
}

func Test_byColumn_Build(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も書かない", func(t *testing.T) {
			t.Parallel()

			assert.NotPanics(t, func() { byColumn{}.Build(nil) })
		})
	})
}

func Test_byColumn_ModifyStatement(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2回渡すとエラーになる", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, sample.Insert(t.Context(), testDB, []sample.Row{{ID: 1}}, byColumn{}, byColumn{}), errByColumn)
		})
	})
}

func Test_byColumn_build(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の数によらず、列の数だけの引数で書く", func(t *testing.T) {
			t.Parallel()

			sql, vars, err := sample.WriteValues(t.Context(), testDB, byColumn{}.build, []string{"id", "amount"}, [][]any{{1, 10}, {2, 20}, {3, 30}})
			require.NoError(t, err)
			assert.Equal(t, `("id","amount") SELECT "id","amount" FROM UNNEST($1::bigint[],$2::bigint[]) AS i ("id","amount")`, sql)
			assert.Equal(t, []any{array[any]{1, 2, 3}, array[any]{10, 20, 30}}, vars)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULLを許す列の値だけが足りない行があれば、NULLで補わずにエラーにする", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.WriteValues(t.Context(), testDB, byColumn{}.build, []string{"id", "amount"}, [][]any{{1, 10}, {2}})
			require.ErrorIs(t, err, errByColumn)
		})

		t.Run("値が列より多い行があれば、捨てずにエラーにする", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.WriteValues(t.Context(), testDB, byColumn{}.build, []string{"id", "amount"}, [][]any{{1, 10}, {2, 20, 30}})
			require.ErrorIs(t, err, errByColumn)
		})

		t.Run("列が無ければエラーになる", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.WriteValues(t.Context(), testDB, byColumn{}.build, nil, [][]any{{}, {}})
			require.ErrorIs(t, err, errByColumn)
		})

		t.Run("行が無ければエラーになる", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.WriteValues(t.Context(), testDB, byColumn{}.build, []string{"id"}, nil)
			require.ErrorIs(t, err, errByColumn)
		})

		t.Run("知らない型の列があれば、DBに送らずにエラーにする", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			quantity := int32(1)
			require.ErrorIs(
				t, sample.InsertColumns(t.Context(), observed, byColumn{}, []sample.Row{{ID: 1, Quantity: &quantity}}, "id", "quantity"), errByColumn,
			)
			assert.Empty(t, queries)
		})
	})
}

package daoexpr

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"
	"go-boilerplate/internal/infrastructure/rdb/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnion(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方の行を合わせ、同じ値は1つにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB,
					sample.Row{ID: 1, Name: "left"}, sample.Row{ID: 2, Name: "both"}, sample.Row{ID: 3, Name: "both"},
					sample.Row{ID: 4, Name: "right"}, sample.Row{ID: 5, Name: "other"})
				got := sample.Unite(ctx, t, testDB, Union, EqAny(sample.Name, []string{"left", "both"}), EqAny(sample.Name, []string{"both", "right"}))
				assert.ElementsMatch(t, []string{"left", "both", "right"}, got)
			})
		})
	})
}

func Test_union_Name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Genが断る句の名前と違う名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "UNION", union{}.Name())
		})
	})
}

func Test_union_MergeClause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された句に触らない", func(t *testing.T) {
			t.Parallel()

			assert.NotPanics(t, func() { union{}.MergeClause(nil) })
		})
	})
}

func Test_union_ModifyStatement(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後から足した条件も、UNIONの前に入る", func(t *testing.T) {
			t.Parallel()

			got, err := sample.WhereSQL("first", "later", union{})
			require.NoError(t, err)
			assert.Equal(t, "WHERE first AND later UNION ?", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件より前に渡すとエラーになる", func(t *testing.T) {
			t.Parallel()

			_, err := sample.WhereSQL("", "later", union{})
			require.ErrorIs(t, err, errUnion)
		})

		t.Run("2回渡すとエラーになる", func(t *testing.T) {
			t.Parallel()

			_, err := sample.WhereSQL("first", "later", union{}, union{})
			require.ErrorIs(t, err, errUnion)
		})
	})
}

func Test_union_Build(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを、かっこで囲まずに引数で渡す", func(t *testing.T) {
			t.Parallel()

			got, err := sample.WhereSQL("first", "later", union{})
			require.NoError(t, err)
			assert.Contains(t, got, " UNION ?")
		})
	})
}

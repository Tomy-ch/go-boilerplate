package daoexpr

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"
	"go-boilerplate/internal/infrastructure/rdb/testkit"

	"github.com/stretchr/testify/assert"
)

func TestJoinLateral(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行ごとに副問い合わせを実行し、返す行の無い行は残さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1}, sample.Row{ID: 5}, sample.Row{ID: 3})
				got := sample.Next(ctx, t, testDB, JoinLateral)
				assert.Equal(t, [][2]int64{{1, 3}, {3, 5}}, got)
			})
		})
	})
}

func Test_lateral_Name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Genが断る句の名前と違う名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "JOIN LATERAL", lateral{}.Name())
		})
	})
}

func Test_lateral_MergeClause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された句に触らない", func(t *testing.T) {
			t.Parallel()

			assert.NotPanics(t, func() { lateral{}.MergeClause(nil) })
		})
	})
}

func Test_lateral_ModifyStatement(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前からある結合の後に足し、同じFROMから作った別の文を変えない", func(t *testing.T) {
			t.Parallel()

			got := sample.JoinSQL(lateral{name: "a"}, lateral{name: "b"})
			assert.Equal(t, []string{
				`"samples" CROSS JOIN "before" INNER JOIN LATERAL (?) AS "a" ON TRUE`,
				`"samples" CROSS JOIN "before" INNER JOIN LATERAL (?) AS "b" ON TRUE`,
			}, got)
		})
	})
}

func Test_lateral_Build(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("副問い合わせを引数で渡し、別名を引用符で囲む", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, sample.JoinSQL(lateral{name: "first"})[0], `INNER JOIN LATERAL (?) AS "first" ON TRUE`)
		})
	})
}

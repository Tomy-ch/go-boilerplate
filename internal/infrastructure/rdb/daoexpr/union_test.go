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
				got := sample.Unite(
					ctx,
					t,
					testDB,
					Union,
					EqAny(sample.Name, []string{"left", "both"}),
					EqAny(sample.Name, []string{"both", "right"}),
				)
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

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後から足した条件も、UNIONの前に入る", func(t *testing.T) {
			t.Parallel()

			_, vars, err := sample.Text(
				sample.Read(
					t.Context(),
					testDB,
					sample.Named("a"),
					union{rows: sample.Read(t.Context(), testDB, sample.Named("c"))},
					sample.Named("b"),
				),
			)
			require.NoError(t, err)
			assert.Equal(t, []any{"a", "b", "c"}, vars)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件より前に渡すとエラーになる", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.Text(
				sample.Read(t.Context(), testDB, union{rows: sample.Read(t.Context(), testDB, sample.Named("c"))}, sample.Named("a")),
			)
			require.ErrorIs(t, err, errUnion)
		})

		t.Run("2回渡すとエラーになる", func(t *testing.T) {
			t.Parallel()

			rows := union{rows: sample.Read(t.Context(), testDB, sample.Named("c"))}
			_, _, err := sample.Text(sample.Read(t.Context(), testDB, sample.Named("a"), rows, rows))
			require.ErrorIs(t, err, errUnion)
		})
	})
}

func Test_union_Build(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の番号を続きにして、かっこで囲まずに書く", func(t *testing.T) {
			t.Parallel()

			sql, _, err := sample.Text(
				sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: sample.Read(t.Context(), testDB, sample.Named("b"))}),
			)
			require.NoError(t, err)
			assert.Regexp(t, `= \$1 UNION SELECT .+ = \$2$`, sql)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した問い合わせが、既に文になっていればエラーになる", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.Text(
				sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: sample.Built(sample.Read(t.Context(), testDB, sample.Named("a")))}),
			)
			require.ErrorIs(t, err, errUnion)
		})

		t.Run("渡した問い合わせを文にするときのエラーを伝える", func(t *testing.T) {
			t.Parallel()

			rows := sample.Read(t.Context(), testDB, sample.FailsOnBuild())
			_, _, err := sample.Text(sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: rows}))
			require.ErrorIs(t, err, sample.ErrClause)
		})

		t.Run("エラーになった文は、DBに送らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a"})
				_, err := sample.IDs(sample.Read(ctx, testDB, sample.Named("a"), union{rows: sample.Read(ctx, testDB, sample.FailsOnBuild())}))
				require.ErrorIs(t, err, sample.ErrClause)
				// 誤った文を送っていれば、トランザクションが中断していて読めない。
				assert.Equal(t, []int64{1}, sample.Find(ctx, t, testDB, EqAny(sample.Name, []string{"a"})))
			})
		})

		t.Run("渡した問い合わせが前から持つエラーを伝える", func(t *testing.T) {
			t.Parallel()

			rows := sample.Read(t.Context(), testDB, sample.Named("a"), sample.FailsOnAdd())
			_, _, err := sample.Text(sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: rows}))
			require.ErrorIs(t, err, sample.ErrClause)
		})
	})
}

package daoexpr

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"
	"go-boilerplate/internal/infrastructure/rdb/testkit"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValueFrom(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	seven := int64(7)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせが選んだ値を、その列だけに入れる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a", Amount: &seven})
				quantity := int32(3)
				require.NoError(
					t,
					sample.InsertFrom(
						ctx,
						t,
						testDB,
						ValueFrom,
						EqAny(sample.Name, []string{"a"}),
						sample.Row{ID: 2, Name: "b", Quantity: &quantity},
					),
				)
				assert.Equal(t, []sample.Row{
					{ID: 1, Name: "a", Amount: &seven},
					{ID: 2, Name: "b", Amount: &seven, Quantity: &quantity},
				}, sample.Rows(ctx, t, testDB))
			})
		})

		t.Run("行が無ければNULLを入れる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a", Amount: &seven})
				require.NoError(
					t,
					sample.InsertFrom(ctx, t, testDB, ValueFrom, EqAny(sample.Name, []string{"none"}), sample.Row{ID: 2, Name: "b", Amount: &seven}),
				)
				assert.Equal(t, []sample.Row{{ID: 1, Name: "a", Amount: &seven}, {ID: 2, Name: "b"}}, sample.Rows(ctx, t, testDB))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2行以上ならPostgreSQLのエラーになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a"}, sample.Row{ID: 2, Name: "a"})
				var pgErr *pgconn.PgError
				require.ErrorAs(
					t,
					sample.InsertFrom(ctx, t, testDB, ValueFrom, EqAny(sample.Name, []string{"a"}), sample.Row{ID: 3, Name: "b"}),
					&pgErr,
				)
				assert.Equal(t, pgerrcode.CardinalityViolation, pgErr.Code)
			})
		})
	})
}

func Test_valueFrom_Name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Genが断るVALUESと違う名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "VALUE FROM", valueFrom{}.Name())
		})
	})
}

func Test_valueFrom_MergeClause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された句に触らない", func(t *testing.T) {
			t.Parallel()

			assert.NotPanics(t, func() { valueFrom{}.MergeClause(nil) })
		})
	})
}

func Test_valueFrom_Build(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も書かない", func(t *testing.T) {
			t.Parallel()

			assert.NotPanics(t, func() { valueFrom{}.Build(nil) })
		})
	})
}

func Test_valueFrom_ModifyStatement(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2回渡すとエラーになる", func(t *testing.T) {
			t.Parallel()

			from := valueFrom{column: "amount", rows: sample.Read(t.Context(), testDB, sample.Named("a"))}
			require.ErrorIs(t, sample.Insert(t.Context(), testDB, []sample.Row{{ID: 1}}, from, from), errValueFrom)
		})
	})
}

func Test_valueFrom_build(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録しない列ならエラーになる", func(t *testing.T) {
			t.Parallel()

			from := valueFrom{column: "none", rows: sample.Read(t.Context(), testDB, sample.Named("a"))}
			require.ErrorIs(t, sample.Insert(t.Context(), testDB, []sample.Row{{ID: 1}}, from), errValueFrom)
		})

		t.Run("2行を登録するとエラーになる", func(t *testing.T) {
			t.Parallel()

			from := valueFrom{column: "amount", rows: sample.Read(t.Context(), testDB, sample.Named("a"))}
			require.ErrorIs(t, sample.Insert(t.Context(), testDB, []sample.Row{{ID: 1}, {ID: 2}}, from), errValueFrom)
		})

		t.Run("問い合わせがエラーなら、登録の文をDBに送らない", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			from := valueFrom{column: "amount", rows: sample.Read(t.Context(), observed, sample.FailsOnBuild())}
			require.ErrorIs(t, sample.Insert(t.Context(), observed, []sample.Row{{ID: 1}}, from), sample.ErrClause)
			assert.Empty(t, queries)
		})
	})
}

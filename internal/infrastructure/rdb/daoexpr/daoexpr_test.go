package daoexpr

import (
	"context"
	"math"
	"slices"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_array_Value(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元の並びを、要素の型のまま返す", func(t *testing.T) {
			t.Parallel()

			got, err := array[string]{"a", "b"}.Value()
			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b"}, got)
		})
	})
}

func TestILikeAny(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, patterns []string) []string {
		t.Helper()
		names := []string{"Alpha", "beta", `50%_\off`, `50x_\off`, `50%x\off`, `50%_xoff`}
		rows := make([]sample.Row, len(names))
		for i, name := range names {
			rows[i] = sample.Row{ID: int64(i), Name: name}
		}
		var got []string
		txm.WithinTx(func(ctx context.Context) {
			sample.Create(ctx, t, testDB, rows...)
			for _, id := range sample.Find(ctx, t, testDB, ILikeAny(sample.Name, patterns)) {
				got = append(got, names[id])
			}
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パターンが1つなら、大文字と小文字を区別せずに一致する行だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"Alpha"}, matched(t, []string{"aLPH%"}))
		})

		t.Run("パターンが複数なら、どれかに一致する行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"Alpha", "beta"}, matched(t, []string{"alpha", "zzz", "BETA"}))
		})

		t.Run("エスケープしたパーセントと下線とバックスラッシュは、文字どおりに一致する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{`50%_\off`}, matched(t, []string{`50\%\_\\off`}))
		})

		t.Run("パターンが空かnilなら、どの行にも一致しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, matched(t, []string{}))
			assert.Empty(t, matched(t, nil))
		})

		t.Run("引数の上限の65535個を超えるパターンも、1つの引数で送れる", func(t *testing.T) {
			t.Parallel()

			patterns := slices.Repeat([]string{"beta"}, 65536)
			assert.Equal(t, []any{array[string](patterns)}, sample.Bind(t.Context(), t, testDB, ILikeAny(sample.Name, patterns)))
			assert.Equal(t, []string{"beta"}, matched(t, patterns))
		})
	})
}

func TestEqAny(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	refs := make([]uuid.UUID, 3)
	for i := range refs {
		ref, err := uuid.New()
		require.NoError(t, err)
		refs[i] = ref
	}
	matched := func(t *testing.T, values []uuid.UUID) []int64 {
		t.Helper()
		var got []int64
		txm.WithinTx(func(ctx context.Context) {
			sample.Create(ctx, t, testDB,
				sample.Row{ID: 1, Name: "a", Ref: &refs[0]}, sample.Row{ID: 2, Name: "b", Ref: &refs[1]}, sample.Row{ID: 3, Name: "c"})
			got = sample.Find(ctx, t, testDB, EqAny(sample.Ref, values))
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値のどれかと等しい行だけを返し、NULLの行は返さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int64{2}, matched(t, refs[1:]))
			assert.Equal(t, []int64{1, 2}, matched(t, refs))
		})

		t.Run("同じ値が2つあっても、行を重ねて返さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int64{1}, matched(t, []uuid.UUID{refs[0], refs[0]}))
		})

		t.Run("値が空かnilなら、どの行も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, matched(t, []uuid.UUID{}))
			assert.Empty(t, matched(t, nil))
		})

		t.Run("文字列の列でも使える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a"}, sample.Row{ID: 2, Name: "A"})
				assert.Equal(t, []int64{1}, sample.Find(ctx, t, testDB, EqAny(sample.Name, []string{"a", "z"})))
			})
		})

		t.Run("引数の上限の65535個を超える値も、1つの引数で送れる", func(t *testing.T) {
			t.Parallel()

			values := slices.Repeat(refs[:1], 65536)
			assert.Equal(t, []any{array[uuid.UUID](values)}, sample.Bind(t.Context(), t, testDB, EqAny(sample.Ref, values)))
			assert.Equal(t, []int64{1}, matched(t, values))
		})
	})
}

func TestEqConst(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値と等しい行だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "in_doubt"}, sample.Row{ID: 2, Name: "dead"}, sample.Row{ID: 3, Name: "DEAD"})
				assert.Equal(t, []int64{1}, sample.Find(ctx, t, testDB, EqConst(sample.Name, "in_doubt")))
				assert.Equal(t, []int64{2}, sample.Find(ctx, t, testDB, EqConst(sample.Name, "dead")))
			})
		})

		t.Run("値を引数で送らない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, sample.Bind(t.Context(), t, testDB, EqConst(sample.Name, "dead")))
		})
	})
}

func TestNotEqConst(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値と異なる行だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "pending"}, sample.Row{ID: 2, Name: "dead"}, sample.Row{ID: 3, Name: "DEAD"})
				assert.Equal(t, []int64{1, 3}, sample.Find(ctx, t, testDB, NotEqConst(sample.Name, "dead")))
			})
		})

		t.Run("値を引数で送らない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, sample.Bind(t.Context(), t, testDB, NotEqConst(sample.Name, "dead")))
		})
	})
}

func TestNotEqAll(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	refs := make([]uuid.UUID, 3)
	for i := range refs {
		ref, err := uuid.New()
		require.NoError(t, err)
		refs[i] = ref
	}
	matched := func(t *testing.T, values []uuid.UUID) []int64 {
		t.Helper()
		var got []int64
		txm.WithinTx(func(ctx context.Context) {
			sample.Create(ctx, t, testDB,
				sample.Row{ID: 1, Name: "a", Ref: &refs[0]}, sample.Row{ID: 2, Name: "b", Ref: &refs[1]}, sample.Row{ID: 3, Name: "c"})
			got = sample.Find(ctx, t, testDB, NotEqAll(sample.Ref, values))
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値のどれとも異なる行だけを返し、NULLの行は返さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int64{1}, matched(t, refs[1:]))
			assert.Equal(t, []int64{1, 2}, matched(t, refs[2:]))
			assert.Empty(t, matched(t, refs))
		})

		t.Run("値が空なら、NULLの行も含めてすべての行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int64{1, 2, 3}, matched(t, []uuid.UUID{}))
		})

		t.Run("値がnilなら、どの行も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, matched(t, nil))
		})

		t.Run("値を1つの引数で送る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []any{array[uuid.UUID](refs)}, sample.Bind(t.Context(), t, testDB, NotEqAll(sample.Ref, refs)))
		})
	})
}

func TestValueOrNull(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	before, err := uuid.New()
	require.NoError(t, err)
	update := func(ctx context.Context, t *testing.T, value *uuid.UUID) {
		t.Helper()
		sample.Create(ctx, t, testDB, sample.Row{ID: 1, Name: "a", Ref: &before})
		sample.Update(ctx, t, testDB, ValueOrNull(sample.Ref, value))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilでなければ、ゼロ値でも、指す値に更新する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				update(ctx, t, &uuid.UUID{})
				assert.Equal(t, []sample.Row{{ID: 1, Name: "a", Ref: &uuid.UUID{}}}, sample.Rows(ctx, t, testDB))
			})
		})

		t.Run("ゼロ値でない値も、指す値に更新する", func(t *testing.T) {
			t.Parallel()

			value, err := uuid.New()
			require.NoError(t, err)
			txm.WithinTx(func(ctx context.Context) {
				update(ctx, t, &value)
				assert.Equal(t, []sample.Row{{ID: 1, Name: "a", Ref: &value}}, sample.Rows(ctx, t, testDB))
			})
		})

		t.Run("nilなら、NULLに更新する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				update(ctx, t, nil)
				assert.Equal(t, []sample.Row{{ID: 1, Name: "a"}}, sample.Rows(ctx, t, testDB))
			})
		})
	})
}

func TestSumBigint(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	sum := func(t *testing.T, rows ...sample.Row) (int64, error) {
		t.Helper()
		var got int64
		var err error
		txm.WithinTx(func(ctx context.Context) {
			sample.Create(ctx, t, testDB, append(rows, sample.Row{ID: 100, Name: "null"})...)
			err = sample.Pick(ctx, t, testDB, SumBigint(sample.Amount), &got)
		})
		return got, err
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULLを除いて合計する", func(t *testing.T) {
			t.Parallel()

			got, err := sum(t, sample.Row{ID: 1, Name: "a", Amount: ptr.To[int64](3)}, sample.Row{ID: 2, Name: "b", Amount: ptr.To[int64](-1)})
			require.NoError(t, err)
			assert.Equal(t, int64(2), got)
		})

		t.Run("NULLの行だけなら、0を返す", func(t *testing.T) {
			t.Parallel()

			got, err := sum(t)
			require.NoError(t, err)
			assert.Zero(t, got)
		})

		t.Run("int64の最大の値を返す", func(t *testing.T) {
			t.Parallel()

			got, err := sum(t, sample.Row{ID: 1, Name: "a", Amount: ptr.To[int64](math.MaxInt64)})
			require.NoError(t, err)
			assert.Equal(t, int64(math.MaxInt64), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("int64に収まらない合計は、エラーになる", func(t *testing.T) {
			t.Parallel()

			_, err := sum(
				t,
				sample.Row{ID: 1, Name: "a", Amount: ptr.To[int64](math.MaxInt64)},
				sample.Row{ID: 2, Name: "b", Amount: ptr.To[int64](1)},
			)
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "22003", pgErr.Code)
		})
	})
}

func TestSumProduct(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	price, err := decimal.Parse("1.005")
	require.NoError(t, err)
	sum := func(t *testing.T, rows ...sample.Row) string {
		t.Helper()
		var got decimal.Decimal
		txm.WithinTx(func(ctx context.Context) {
			sample.Create(ctx, t, testDB, append(rows, sample.Row{ID: 100, Name: "null"})...)
			require.NoError(t, sample.Pick(ctx, t, testDB, SumProduct(sample.Price, sample.Quantity), &got))
		})
		return got.String()
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行ごとの積を、丸めずに合計する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "5.025", sum(
				t,
				sample.Row{
					ID:       1,
					Name:     "a",
					Price:    &price,
					Quantity: ptr.To[int32](2),
				},
				sample.Row{ID: 2, Name: "b", Price: &price, Quantity: ptr.To[int32](3)},
			))
		})

		t.Run("NULLの行だけなら、0を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "0", sum(t))
		})
	})
}

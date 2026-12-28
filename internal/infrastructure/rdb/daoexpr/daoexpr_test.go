package daoexpr

import (
	"context"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgcount"
	"go-boilerplate/pkg/uuid"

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
		var keys []string
		txm.WithinTx(func(ctx context.Context) {
			scope, err := uuid.New()
			require.NoError(t, err)
			q := query.Use(driver.Gorm(ctx, testDB))
			for _, key := range []string{"Alpha", "beta", `50%_\off`, `50x_\off`, `50%x\off`, `50%_xoff`} {
				id, err := uuid.New()
				require.NoError(t, err)
				require.NoError(t, q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "daoexpr.test_create")).
					Create(&model.IdempotencyKey{
						ID: id, Scope: scope.String(), IdempotencyKey: key, RequestMethod: "POST", RequestPath: "/",
						RequestFingerprint: []byte{1}, Status: "claimed", CreatedAt: time.Now(), ExpiresAt: time.Now(),
					}))
			}
			rows, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "daoexpr.test_ilike_any")).
				Where(q.IdempotencyKey.Scope.Eq(scope.String())).
				Where(ILikeAny(q.IdempotencyKey.IdempotencyKey, patterns)).
				Find()
			require.NoError(t, err)
			for _, row := range rows {
				keys = append(keys, row.IdempotencyKey)
			}
		})
		return keys
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パターンが1つなら、大文字と小文字を区別せずに一致する行だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"Alpha"}, matched(t, []string{"aLPH%"}))
		})

		t.Run("パターンが複数なら、どれかに一致する行を返す", func(t *testing.T) {
			t.Parallel()

			assert.ElementsMatch(t, []string{"Alpha", "beta"}, matched(t, []string{"alpha", "zzz", "BETA"}))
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

		t.Run("パターンが1個・3個・100個のどれでも、1つの引数で送る", func(t *testing.T) {
			t.Parallel()

			counter := pgcount.Start(t)
			countedDB := testkit.NewObservedTestDB(t, func(testkit.ObservedQuery) {}, counter.Route)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			binds := func(count int) []int {
				q := query.Use(driver.Gorm(ctx, countedDB))
				counter.Reset()
				_, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "daoexpr.test_binds")).
					Where(ILikeAny(q.IdempotencyKey.IdempotencyKey, slices.Repeat([]string{"zzz"}, count))).
					Find()
				require.NoError(t, err)
				return counter.Snapshot().Binds
			}

			assert.Equal(t, []int{1}, binds(1))
			assert.Equal(t, []int{1}, binds(3))
			assert.Equal(t, []int{1}, binds(100))
		})
	})
}

func TestValueOrNull(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	updated := func(t *testing.T, value *int32) *int32 {
		t.Helper()
		var got *int32
		txm.WithinTx(func(ctx context.Context) {
			id, err := uuid.New()
			require.NoError(t, err)
			q := query.Use(driver.Gorm(ctx, testDB))
			before := int32(200)
			require.NoError(t, q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "daoexpr.test_create")).
				Create(&model.IdempotencyKey{
					ID: id, Scope: id.String(), IdempotencyKey: "key", RequestMethod: "POST", RequestPath: "/",
					RequestFingerprint: []byte{1}, Status: "claimed", ResponseStatus: &before, CreatedAt: time.Now(), ExpiresAt: time.Now(),
				}))
			_, err = q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "daoexpr.test_value_or_null")).
				Where(q.IdempotencyKey.ID.Eq(id)).
				UpdateSimple(ValueOrNull(q.IdempotencyKey.ResponseStatus, value))
			require.NoError(t, err)
			row, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "daoexpr.test_take")).
				Where(q.IdempotencyKey.ID.Eq(id)).
				Take()
			require.NoError(t, err)
			got = row.ResponseStatus
		})
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilでなければ、ゼロ値でも、指す値に更新する", func(t *testing.T) {
			t.Parallel()

			value := int32(0)
			assert.Equal(t, &value, updated(t, &value))
		})

		t.Run("ゼロ値でない値も、指す値に更新する", func(t *testing.T) {
			t.Parallel()

			value := int32(201)
			assert.Equal(t, &value, updated(t, &value))
		})

		t.Run("nilなら、NULLに更新する", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, updated(t, nil))
		})
	})
}

package user

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertSelectsAllUserColumns は、sql が users の表のすべての列を返すことを検証します。
func assertSelectsAllUserColumns(t *testing.T, sql string, args ...any) {
	t.Helper()

	testDB := testkit.NewTestDB(t)
	testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
		drv := driver.New(ctx, testDB)
		var columns []string
		require.NoError(t, drv.QueryRow(ctx,
			"SELECT array_agg(column_name::TEXT) FROM information_schema.columns "+
				"WHERE table_schema = current_schema() AND table_name = 'users'").Scan(&columns))
		require.NotEmpty(t, columns)

		rows, err := drv.Query(ctx, sql, args...)
		require.NoError(t, err)
		defer rows.Close()
		fields := rows.FieldDescriptions()
		selected := make([]string, 0, len(fields))
		for _, field := range fields {
			selected = append(selected, field.Name)
		}
		rows.Close()
		require.NoError(t, rows.Err())

		assert.Subset(t, selected, columns)
	})
}

func Test_listUsersSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全員の一覧が、利用者の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			assertSelectsAllUserColumns(t, listUsersSQL, 0, 0)
		})

		t.Run("在籍中の一覧が、利用者の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			assertSelectsAllUserColumns(t, listActiveUsersSQL, 0, 0)
		})

		t.Run("退会済みの一覧が、利用者の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			assertSelectsAllUserColumns(t, listDeletedUsersSQL, 0, 0)
		})
	})
}

func Test_searchUsersSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全員の検索が、利用者の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			assertSelectsAllUserColumns(t, searchUsersSQL, []string{"%"}, 0, 0)
		})

		t.Run("在籍中の検索が、利用者の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			assertSelectsAllUserColumns(t, searchActiveUsersSQL, []string{"%"}, 0, 0)
		})

		t.Run("退会済みの検索が、利用者の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			assertSelectsAllUserColumns(t, searchDeletedUsersSQL, []string{"%"}, 0, 0)
		})
	})
}

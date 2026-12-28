package testkit

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewObservedTestDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の付いた文の成功と失敗を、実行した順に渡す", func(t *testing.T) {
			t.Parallel()

			var got []ObservedQuery
			db := NewObservedTestDB(t, func(q ObservedQuery) { got = append(got, q) })

			tx, err := db.Begin(context.Background())
			require.NoError(t, err)
			_, err = tx.Exec(driver.WithQueryName(context.Background(), "test.one"), "SELECT 1")
			require.NoError(t, err)
			_, err = tx.Exec(context.Background(), "SELECT 2")
			require.NoError(t, err)
			_, err = tx.Exec(driver.WithQueryName(context.Background(), "test.broken"), "SELECT 1 / 0")
			require.Error(t, err)
			require.NoError(t, tx.Rollback(context.Background()))

			assert.Equal(t, []ObservedQuery{
				{Name: "test.one", Status: "success"},
				{Name: "test.broken", Status: "error", ErrorClass: "unknown"},
			}, got)
		})

		t.Run("渡した設定で接続を作る", func(t *testing.T) {
			t.Parallel()

			db := NewObservedTestDB(t, func(ObservedQuery) {}, func(l *config.Loader) { l.DBConnection.MaxConns = 1 })
			tx, err := db.Begin(context.Background())
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, err = db.Begin(ctx)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NoError(t, tx.Rollback(context.Background()))
		})
	})
}

func Test_queryObserver_Observe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の無い文は渡さない", func(t *testing.T) {
			t.Parallel()

			var got []ObservedQuery
			o := queryObserver(func(q ObservedQuery) { got = append(got, q) })

			o.Observe(context.Background(), driver.QueryAttrs{Status: "success"})
			o.Observe(context.Background(), driver.QueryAttrs{QueryName: "test.one", Status: "error", ErrorClass: "timeout"})

			assert.Equal(t, []ObservedQuery{{Name: "test.one", Status: "error", ErrorClass: "timeout"}}, got)
		})
	})
}

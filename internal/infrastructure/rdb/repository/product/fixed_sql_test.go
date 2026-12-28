package product

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_lockProductsByIDsSQL(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品の表のすべての列を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				var columns []string
				require.NoError(t, drv.QueryRow(ctx,
					"SELECT array_agg(column_name::TEXT) FROM information_schema.columns "+
						"WHERE table_schema = current_schema() AND table_name = 'products'").Scan(&columns))
				require.NotEmpty(t, columns)

				rows, err := drv.Query(ctx, lockProductsByIDsSQL, []uuid.UUID{})
				require.NoError(t, err)
				defer rows.Close()
				fields := rows.FieldDescriptions()
				selected := make([]string, 0, len(fields))
				for _, f := range fields {
					selected = append(selected, f.Name)
				}
				rows.Close()
				require.NoError(t, rows.Err())

				assert.Subset(t, selected, columns)
			})
		})
	})
}

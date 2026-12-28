package coupon

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireMissingColumnRejected(t *testing.T, column string, idCount, userIDCount int) {
	t.Helper()

	n := max(idCount, userIDCount)
	e := newIsolatedCoupons(t, n, ignoreStatements)
	ctx, cancel := context.WithTimeout(t.Context(), isolatedDeadline)
	defer cancel()
	ids := make([]uuid.UUID, n)
	discountKinds, scopeKinds := make([]int16, n), make([]int16, n)
	discountValues := make([]decimal.Decimal, n)
	expiresAts, issuedAts := make([]time.Time, n), make([]time.Time, n)
	for i, userID := range e.userIDs {
		c := newCoupon(t, flatAttributes(t, userID))
		discountKind, err := safecast.IntToInt16(c.Discount().Kind().Code())
		require.NoError(t, err)
		scopeKind, err := safecast.IntToInt16(c.Scope().Kind().Code())
		require.NoError(t, err)
		ids[i], discountKinds[i], discountValues[i] = c.ID(), discountKind, c.Discount().Value()
		scopeKinds[i], expiresAts[i], issuedAts[i] = scopeKind, c.ExpiresAt(), c.IssuedAt()
	}

	result := driver.Gorm(driver.WithQueryName(ctx, "test.insert_all"), e.db).Exec(
		insertCouponsSQL,
		ids[:idCount], e.userIDs[:userIDCount], discountKinds, discountValues, make([]*int64, n), scopeKinds,
		make([]*uuid.UUID, n), make([]*int64, n), make([]*time.Time, n), expiresAts, issuedAts,
	)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, result.Error, &pgErr)
	assert.Equal(t, "23502", pgErr.Code)
	assert.Equal(t, column, pgErr.ColumnName)
	assert.Zero(t, e.countCoupons(ctx, t, e.outside))
}

func Test_insertCouponsSQL(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDの配列だけが短いと、余りを落とさずに失敗し、1行も入れない", func(t *testing.T) {
			t.Parallel()
			requireMissingColumnRejected(t, "id", 2, 3)
		})

		t.Run("受給者の配列だけが短いと、余りを落とさずに失敗し、1行も入れない", func(t *testing.T) {
			t.Parallel()
			requireMissingColumnRejected(t, "user_id", 3, 2)
		})
	})
}

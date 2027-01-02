package user

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"

	"github.com/stretchr/testify/require"
)

func (e accessEnv) countEvents(ctx context.Context, t *testing.T) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, e.db))
	n, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "user.test_count_events")).
		Where(q.Outbox.AggregateID.Eq(e.target.String())).
		Count()
	require.NoError(t, err)
	return n
}

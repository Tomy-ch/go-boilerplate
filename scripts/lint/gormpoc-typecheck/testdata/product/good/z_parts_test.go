package good

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"

	"gorm.io/gen"
)

func conditions(q *query.Query, excluded []string) []gen.Condition {
	var out []gen.Condition
	if len(excluded) > 0 {
		out = append(out, q.Outbox.Status.NotIn(excluded...))
	}
	return out
}

type suite struct{}

func (suite) TestMethod() {}

func Testhelper(*testing.T) {}

func TestMain(m *testing.M) { m.Run() }

// TestStore_Count は、台帳に書ける試験です。試験の中の固定の SQL は、台帳に書きません。
func TestStore_Count(*testing.T) {
	_ = func(ctx context.Context, db driver.DatabaseDriver) error {
		return driver.Gorm(driver.WithQueryName(ctx, "good.test"), db).Exec(timeoutSQL).Error
	}
}

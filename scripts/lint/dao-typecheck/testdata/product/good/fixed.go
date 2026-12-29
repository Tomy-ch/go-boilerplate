package good

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/driver"
)

const (
	countSQL   = `SELECT count(*) FROM outbox WHERE id = ANY($1) OR attempts > $2 AND attempts < $2 + 5`
	lastSQL    = "SELECT id FROM outbox ORDER BY id DESC LIMIT 1"
	timeoutSQL = "SET LOCAL lock_timeout = '3s'"
)

type Store struct {
	db driver.DatabaseDriver
}

func (s *Store) Count(ctx context.Context, ids []int64) (int64, error) {
	if err := driver.Gorm(driver.WithQueryName(ctx, "good.timeout"), s.db).Exec(timeoutSQL).Error; err != nil {
		return 0, err
	}
	var n, last int64
	res := driver.Gorm(driver.WithQueryName(ctx, "good.count"), s.db).Raw(countSQL, ids, 3).Scan(&n)
	if res.Error != nil || res.RowsAffected == 0 {
		return 0, res.Error
	}
	return n + last, driver.Gorm(driver.WithQueryName(ctx, "good.last"), s.db).Raw(lastSQL).Take(&last).Error
}

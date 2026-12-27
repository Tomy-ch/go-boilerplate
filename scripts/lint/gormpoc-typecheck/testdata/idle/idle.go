package idle

import (
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var idle = func(db *gorm.DB) {
	q := query.Use(db)
	_ = q
}

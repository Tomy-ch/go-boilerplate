package outside

import (
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"gorm.io/gorm"
)

var other = func(db *gorm.DB) { query.Use(db) }

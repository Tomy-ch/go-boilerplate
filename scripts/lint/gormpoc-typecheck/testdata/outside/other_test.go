package outside

import (
	"go-boilerplate/scripts/lint/gormpoc-typecheck/testdata/dao/pg/query"

	"gorm.io/gorm"
)

var other = func(db *gorm.DB) { query.Use(db) }

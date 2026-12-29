package outside

import (
	"go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/query"

	"gorm.io/gorm"
)

var other = func(db *gorm.DB) { query.Use(db) }

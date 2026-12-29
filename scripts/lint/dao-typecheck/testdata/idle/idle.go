package idle

import (
	"go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/query"

	"gorm.io/gorm"
)

var idle = func(db *gorm.DB) {
	q := query.Use(db)
	_ = q
}

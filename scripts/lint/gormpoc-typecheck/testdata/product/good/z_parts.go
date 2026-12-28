package good

import (
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"

	"gorm.io/gen"
)

func conditions(q *query.Query, excluded []string) []gen.Condition {
	var out []gen.Condition
	if len(excluded) > 0 {
		out = append(out, q.Outbox.Status.NotIn(excluded...))
	}
	return out
}

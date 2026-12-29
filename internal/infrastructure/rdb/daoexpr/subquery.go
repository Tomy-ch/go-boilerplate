package daoexpr

import (
	"slices"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errSubquery = xerrors.New("the query is already built, or is not a part of a GORM statement")

type subquery struct{ rows *gorm.DB }

// Build は、rows を文にして、引数の番号を続きにします。rows のエラーは、GORM の AddVar と違い、外側の文に伝えます。
func (q subquery) Build(b clause.Builder) {
	s, ok := b.(*gorm.Statement)
	if !ok || q.rows.Statement.SQL.Len() > 0 {
		_ = b.AddError(errSubquery)
		return
	}
	built := q.rows.Session(&gorm.Session{DryRun: true, Initialized: true})
	built.Statement.Vars = slices.Clone(s.Vars)
	built = built.Callback().Query().Execute(built)
	if built.Error != nil {
		_ = b.AddError(built.Error)
		return
	}
	_, _ = b.WriteString(built.Statement.SQL.String())
	s.Vars = built.Statement.Vars
}

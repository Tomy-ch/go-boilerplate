package daoexpr

import (
	"slices"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errValueFrom = xerrors.New("ValueFrom needs one row and a column that the insert writes, once")

type valueFrom struct {
	column string
	rows   *gorm.DB
}

// ValueFrom は、登録する 1 行の column に、rows が選ぶ値を入れる句を返します。Create の前の Clauses に渡します。
// rows の行が無ければ NULL を入れます。2 行以上なら、PostgreSQL がエラーにします。
func ValueFrom(column field.IColumnName, rows interface {
	gen.SubQuery
	UnderlyingDB() *gorm.DB
},
) clause.Expression {
	return valueFrom{column: column.ColumnName().String(), rows: rows.UnderlyingDB()}
}

// Name は、Gen の句の検査に渡る名前を返します。Gen は VALUES を断ります。
func (valueFrom) Name() string { return "VALUE FROM" }

// MergeClause は、何もしません。
func (valueFrom) MergeClause(*clause.Clause) {
	// 値を替えるのは ModifyStatement。
}

// Build は、何も書きません。
func (valueFrom) Build(clause.Builder) {
	// 値を替えるのは ModifyStatement。
}

// ModifyStatement は、VALUES の書き方を替えます。GORM は、後で VALUES に行を入れるときに、書き方を残します。
func (v valueFrom) ModifyStatement(s *gorm.Statement) {
	values := s.Clauses[clause.Values{}.Name()]
	if values.Builder != nil {
		_ = s.AddError(errValueFrom)
		return
	}
	values.Builder = v.build
	s.Clauses[clause.Values{}.Name()] = values
}

func (v valueFrom) build(c clause.Clause, b clause.Builder) {
	values, _ := c.Expression.(clause.Values)
	i := slices.IndexFunc(values.Columns, func(column clause.Column) bool { return column.Name == v.column })
	if i < 0 || len(values.Values) != 1 {
		_ = b.AddError(errValueFrom)
		return
	}
	values.Values[0][i] = clause.Expr{SQL: "(?)", Vars: []any{subquery{rows: v.rows}}}
	values.Build(b)
}

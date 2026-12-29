package daoexpr

import (
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errUnion = xerrors.New("union must join two built queries once, after a condition")

type union struct {
	rows *gorm.DB
}

// Union は、渡した先の問い合わせの行と rows の行を合わせ、同じ行を 1 つにする句を返します。
// 条件を付けた後の Clauses に、1 回だけ渡します。違うか、rows を文にできなければ、その問い合わせは送らずにエラーになります。
func Union(rows interface {
	gen.SubQuery
	UnderlyingDB() *gorm.DB
},
) clause.Expression {
	return union{rows: rows.UnderlyingDB()}
}

// Name は、Gen の句の検査に渡る名前を返します。
func (union) Name() string { return "UNION" }

// MergeClause は、何もしません。句を足すのは ModifyStatement です。
func (union) MergeClause(*clause.Clause) {}

// ModifyStatement は、WHERE の後ろに置きます。後から足した条件も、UNION の前に入ります。
func (u union) ModifyStatement(s *gorm.Statement) {
	where, ok := s.Clauses[clause.Where{}.Name()]
	if !ok || where.AfterExpression != nil {
		_ = s.AddError(errUnion)
		return
	}
	where.AfterExpression = u
	s.Clauses[clause.Where{}.Name()] = where
}

// Build は、UNION の後に rows の文を書きます。
func (u union) Build(b clause.Builder) {
	_, _ = b.WriteString("UNION ")
	b.AddVar(b, subquery{rows: u.rows})
}

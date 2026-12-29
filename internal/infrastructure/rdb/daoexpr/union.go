package daoexpr

import (
	"slices"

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

// MergeClause は、何もしません。
func (union) MergeClause(*clause.Clause) {
	// 句を足すのは ModifyStatement。
}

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

// Build は、rows を文にして、引数の番号を続きにします。rows のエラーは、GORM の AddVar と違い、手前の問い合わせに伝えます。
func (u union) Build(b clause.Builder) {
	s, ok := b.(*gorm.Statement)
	if !ok || u.rows.Statement.SQL.Len() > 0 {
		_ = b.AddError(errUnion)
		return
	}
	built := u.rows.Session(&gorm.Session{DryRun: true, Initialized: true})
	built.Statement.Vars = slices.Clone(s.Vars)
	built = built.Callback().Query().Execute(built)
	if built.Error != nil {
		_ = b.AddError(built.Error)
		return
	}
	_, _ = b.WriteString("UNION ")
	_, _ = b.WriteString(built.Statement.SQL.String())
	s.Vars = built.Statement.Vars
}

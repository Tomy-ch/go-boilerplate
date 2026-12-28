package daoexpr

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// lateral は、FROM の最後に足す INNER JOIN LATERAL です。
type lateral struct {
	rows *gorm.DB
	name string
}

// JoinLateral は、結合済みの表の行ごとに rows を実行し、その行を as の別名で内部結合する句を返します。
// Clauses に渡します。rows が返す行の無い行は、結果に残りません。
func JoinLateral(rows interface{ UnderlyingDB() *gorm.DB }, as interface{ Alias() string }) clause.Expression {
	return lateral{rows: rows.UnderlyingDB(), name: as.Alias()}
}

// Name は、Gen が句を見分ける名前を返します。
func (lateral) Name() string { return "JOIN LATERAL" }

// MergeClause は、何もしません。句を足すのは ModifyStatement です。
func (lateral) MergeClause(*clause.Clause) {}

// ModifyStatement は、前からある結合を残して、結合を 1 つ足します。
func (l lateral) ModifyStatement(s *gorm.Statement) {
	from, _ := s.Clauses[clause.From{}.Name()].Expression.(clause.From)
	from.Joins = append(from.Joins[:len(from.Joins):len(from.Joins)], clause.Join{Expression: l})
	s.AddClause(from)
}

// Build は、結合の SQL を書きます。
func (l lateral) Build(b clause.Builder) {
	_, _ = b.WriteString("INNER JOIN LATERAL (")
	b.AddVar(b, l.rows)
	_, _ = b.WriteString(") AS ")
	b.WriteQuoted(l.name)
	_, _ = b.WriteString(" ON TRUE")
}

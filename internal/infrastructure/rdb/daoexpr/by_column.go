package daoexpr

import (
	"slices"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errByColumn = xerrors.New("InsertByColumn needs rows of the same columns, of the types that it knows, once")

type byColumn struct{}

// InsertByColumn は、行をいくつ登録しても、列ごとに 1 つの配列の引数で送る句を返します。Create の前の Clauses に渡します。
// 列の型は、uuid・smallint・bigint・numeric・timestamp with time zone のどれかです。ほかの型の列があれば、送る前にエラーにします。
func InsertByColumn() clause.Expression {
	return byColumn{}
}

// Name は、Gen の句の検査に渡る名前を返します。Gen は VALUES を断ります。
func (byColumn) Name() string { return "INSERT BY COLUMN" }

// MergeClause は、何もしません。
func (byColumn) MergeClause(*clause.Clause) {
	// 値の書き方を替えるのは ModifyStatement。
}

// Build は、何も書きません。
func (byColumn) Build(clause.Builder) {
	// 値の書き方を替えるのは ModifyStatement。
}

// ModifyStatement は、VALUES の書き方を替えます。GORM は、後で VALUES に行を入れるときに、書き方を残します。
func (i byColumn) ModifyStatement(s *gorm.Statement) {
	values := s.Clauses[clause.Values{}.Name()]
	if values.Builder != nil {
		_ = s.AddError(errByColumn)
		return
	}
	values.Builder = i.build
	s.Clauses[clause.Values{}.Name()] = values
}

func (byColumn) build(c clause.Clause, b clause.Builder) {
	values, _ := c.Expression.(clause.Values)
	s, ok := b.(*gorm.Statement)
	uneven := func(row []any) bool { return len(row) != len(values.Columns) }
	if !ok || s.Schema == nil || len(values.Columns) == 0 || len(values.Values) == 0 || slices.ContainsFunc(values.Values, uneven) {
		_ = b.AddError(errByColumn)
		return
	}
	b.WriteQuoted(values.Columns)
	_, _ = b.WriteString(" SELECT ")
	for i, column := range values.Columns {
		if i > 0 {
			_, _ = b.WriteString(",")
		}
		b.WriteQuoted(column)
	}
	_, _ = b.WriteString(" FROM UNNEST(")
	for i, column := range values.Columns {
		if i > 0 {
			_, _ = b.WriteString(",")
		}
		sent := make(array[any], len(values.Values))
		for j, row := range values.Values {
			sent[j] = row[i]
		}
		b.AddVar(b, sent)
		switch s.Schema.LookUpField(column.Name).DataType {
		case "uuid":
			_, _ = b.WriteString("::uuid[]")
		case "smallint":
			_, _ = b.WriteString("::smallint[]")
		case "bigint":
			_, _ = b.WriteString("::bigint[]")
		case "numeric":
			_, _ = b.WriteString("::numeric[]")
		case "timestamp with time zone":
			_, _ = b.WriteString("::timestamptz[]")
		default:
			_ = b.AddError(errByColumn)
			return
		}
	}
	_, _ = b.WriteString(") AS i ")
	b.WriteQuoted(values.Columns)
}

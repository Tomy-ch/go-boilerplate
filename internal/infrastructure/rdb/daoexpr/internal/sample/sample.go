// Package sample は、daoexpr の部品を試すための、業務に関わらない表を提供します。
package sample

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	tableName  = "samples"
	insertName = "sample.insert"

	// 表を作る文は DAO で書けないので、SQL で書きます。
	createSQL = `CREATE TEMPORARY TABLE samples (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    ref UUID,
    amount BIGINT,
    price NUMERIC,
    quantity INTEGER
) ON COMMIT DROP`
)

var (
	// Parent は、親を指す見本の関連です。
	Parent = field.NewRelation("Parent", "Parent")
	// Children は、子の集合を指す見本の関連です。
	Children = field.NewRelation("Children", "Child")

	// ErrClause は、FailsOnAdd と FailsOnBuild の句が足すエラーです。
	ErrClause = xerrors.New("clause failed")

	// Name は、NULL の無い文字列の列です。
	Name = field.NewString(tableName, "name")
	// Ref は、NULL になり得る UUID の列です。
	Ref = field.NewValuerNumber[uuid.UUID](tableName, "ref")
	// Amount は、NULL になり得る bigint の列です。
	Amount = field.NewInt64(tableName, "amount")
	// Price は、NULL になり得る numeric の列です。
	Price = field.NewValuerNumber[decimal.Decimal](tableName, "price")
	// Quantity は、NULL になり得る integer の列です。
	Quantity = field.NewInt32(tableName, "quantity")
)

// Row は、見本の表の 1 行です。
type Row struct {
	ID       int64            `gorm:"column:id;primaryKey;autoIncrement:false;type:bigint"`
	Name     string           `gorm:"column:name;type:text"`
	Ref      *uuid.UUID       `gorm:"column:ref;type:uuid"`
	Amount   *int64           `gorm:"column:amount;type:bigint"`
	Price    *decimal.Decimal `gorm:"column:price;type:numeric"`
	Quantity *int32           `gorm:"column:quantity;type:integer"`
}

// Join は、rows の行を as の別名で結合する句を返す関数です。
type Join = func(rows interface{ UnderlyingDB() *gorm.DB }, as interface{ Alias() string }) clause.Expression

// Union は、rows の行を合わせる句を返す関数です。
type Union = func(rows interface {
	gen.SubQuery
	UnderlyingDB() *gorm.DB
}) clause.Expression

// ValueFrom は、登録する行の column の値を rows から選ぶ句を返す関数です。
type ValueFrom = func(column field.IColumnName, rows interface {
	gen.SubQuery
	UnderlyingDB() *gorm.DB
}) clause.Expression

// failing は、付けるときか、文に書くときにエラーになる句です。
type failing struct{ onAdd bool }

// written は、句が書いた SQL を溜めます。引数は ? で書きます。
type written struct{ strings.Builder }

// Path は、関連 r のパスを返します。
func Path(r field.RelationField) string {
	return r.Path()
}

// WriteQuoted は、clause.Table なら表の名前、ほかは文字列にした値を、引用符で囲んで書きます。
func (w *written) WriteQuoted(field any) {
	name := fmt.Sprint(field)
	if t, ok := field.(clause.Table); ok {
		name = t.Name
	}
	_, _ = w.WriteString(`"` + name + `"`)
}

// AddVar は、値の代わりに ? を書きます。
func (w *written) AddVar(clause.Writer, ...any) { _, _ = w.WriteString("?") }

// AddError は、err をそのまま返します。
func (*written) AddError(err error) error { return err }

// TableName は、見本の表の名前を返します。
func (*Row) TableName() string { return tableName }

// Create は、ctx のトランザクションの中だけにある見本の表を作り、rows を入れます。
func Create(ctx context.Context, t *testing.T, db driver.DatabaseDriver, rows ...Row) {
	t.Helper()
	gormDB := driver.Gorm(driver.WithQueryName(ctx, "sample.create"), db)
	require.NoError(t, gormDB.Exec(createSQL).Error)
	require.NoError(t, gormDB.Create(&rows).Error)
}

// Find は、condition に合う行の ID を、小さい順に返します。
func Find(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition field.Expr) []int64 {
	t.Helper()
	var ids []int64
	require.NoError(t, where(ctx, t, db, condition).Order("id").Pluck("id", &ids).Error)
	return ids
}

// Rows は、すべての行を、ID の小さい順に返します。
func Rows(ctx context.Context, t *testing.T, db driver.DatabaseDriver) []Row {
	t.Helper()
	var rows []Row
	require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "sample.rows"), db).Order("id").Find(&rows).Error)
	return rows
}

// Pick は、すべての行から value を 1 つ読み、dest に入れます。
func Pick(ctx context.Context, t *testing.T, db driver.DatabaseDriver, value field.Expr, dest any) error {
	t.Helper()
	return do(ctx, t, db, Name.IsNotNull()).Select(value.As("value")).Scan(dest)
}

// Update は、すべての行を assignment で更新します。
func Update(ctx context.Context, t *testing.T, db driver.DatabaseDriver, assignment field.AssignExpr) {
	t.Helper()
	filtered := do(ctx, t, db, Name.IsNotNull())
	_, err := filtered.UpdateSimple(assignment)
	require.NoError(t, err)
}

// Next は、join で「ID が次に大きい行」を 1 つ結合して読み、元の行と次の行の ID の組を、元の ID の小さい順に返します。
func Next(ctx context.Context, t *testing.T, db driver.DatabaseDriver, join Join) [][2]int64 {
	t.Helper()
	named := func(alias string) (*gen.DO, field.Int64) {
		var base gen.DO
		base.UseDB(driver.Gorm(driver.WithQueryName(ctx, "sample.query"), db))
		base.UseModel(&Row{})
		as, ok := base.As(alias).(*gen.DO)
		require.True(t, ok)
		return as, field.NewInt64(alias, "id")
	}
	later, laterID := named("later")
	next, nextID := named("next")
	id := field.NewInt64(tableName, "id")
	rows, ok := later.Select(field.NewAsterisk("later")).Where(laterID.GtCol(id)).Order(laterID).Limit(1).(*gen.DO)
	require.True(t, ok)
	var pairs []struct{ ID, NextID int64 }
	require.NoError(t, do(ctx, t, db, Name.IsNotNull()).Clauses(join(rows, next)).Select(id, nextID.As("next_id")).Order(id).Scan(&pairs))
	got := make([][2]int64, len(pairs))
	for i, p := range pairs {
		got[i] = [2]int64{p.ID, p.NextID}
	}
	return got
}

// Unite は、first に合う行と second に合う行の Name を union で合わせて読み、返された順に返します。
func Unite(ctx context.Context, t *testing.T, db driver.DatabaseDriver, union Union, first, second field.Expr) []string {
	t.Helper()
	var found []struct{ Name string }
	require.NoError(t, do(ctx, t, db, first).Select(Name).Clauses(union(values(ctx, t, db, second, Name))).Scan(&found))
	names := make([]string, len(found))
	for i, row := range found {
		names[i] = row.Name
	}
	return names
}

// values は、condition に合う行の column を選ぶ問い合わせを、文にせずに返します。
func values(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition, column field.Expr) *gen.DO {
	t.Helper()
	rows, ok := do(ctx, t, db, condition).Select(column).(*gen.DO)
	require.True(t, ok)
	return rows
}

// Insert は、clauses を前から順に付けて rows を登録します。
func Insert(ctx context.Context, db driver.DatabaseDriver, rows []Row, clauses ...clause.Expression) error {
	insert := driver.Gorm(driver.WithQueryName(ctx, insertName), db)
	for _, c := range clauses {
		insert = insert.Clauses(c)
	}
	return insert.Create(&rows).Error
}

// InsertFrom は、condition に合う行の Amount を from で選んで、row を登録します。
func InsertFrom(ctx context.Context, t *testing.T, db driver.DatabaseDriver, from ValueFrom, condition field.Expr, row Row) error {
	t.Helper()
	return Insert(ctx, db, []Row{row}, from(Amount, values(ctx, t, db, condition, Amount)))
}

// InsertColumns は、clause を付けて、rows の columns だけを登録します。
func InsertColumns(ctx context.Context, db driver.DatabaseDriver, clause clause.Expression, rows []Row, columns ...string) error {
	return driver.Gorm(driver.WithQueryName(ctx, insertName), db).Clauses(clause).Select(columns).Create(&rows).Error
}

// WriteValues は、columns と rows の VALUES を write に渡し、書かれた SQL と引数と、エラーを返します。
func WriteValues(
	ctx context.Context, db driver.DatabaseDriver, write func(clause.Clause, clause.Builder), columns []string, rows [][]any,
) (string, []any, error) {
	insert := driver.Gorm(driver.WithQueryName(ctx, insertName), db).Model(&Row{})
	if err := insert.Statement.Parse(&Row{}); err != nil {
		return "", nil, err
	}
	values := clause.Values{Columns: make([]clause.Column, len(columns)), Values: rows}
	for i, name := range columns {
		values.Columns[i].Name = name
	}
	write(clause.Clause{Expression: values}, insert.Statement)
	return insert.Statement.SQL.String(), insert.Statement.Vars, insert.Statement.Error
}

// Named は、Name が name の行だけにする条件の句を返します。
func Named(name string) clause.Where {
	return clause.Where{Exprs: []clause.Expression{Name.Eq(name)}}
}

// ModifyStatement は、FailsOnAdd の句なら、ErrClause を足します。
func (f failing) ModifyStatement(s *gorm.Statement) {
	if f.onAdd {
		_ = s.AddError(ErrClause)
	}
}

// Build は、ErrClause を足します。
func (failing) Build(b clause.Builder) { _ = b.AddError(ErrClause) }

// FailsOnAdd は、問い合わせに付けるときに ErrClause になる句を返します。
func FailsOnAdd() clause.Expression { return failing{onAdd: true} }

// FailsOnBuild は、文に書くときに ErrClause になる条件の句を返します。
func FailsOnBuild() clause.Expression {
	return clause.Where{Exprs: []clause.Expression{failing{}}}
}

// Read は、clauses を前から順に付けて見本の表を読む問い合わせを、文にせずに返します。
func Read(ctx context.Context, db driver.DatabaseDriver, clauses ...clause.Expression) *gorm.DB {
	read := driver.Gorm(driver.WithQueryName(ctx, "sample.read"), db).Model(&Row{})
	for _, c := range clauses {
		read = read.Clauses(c)
	}
	return read
}

// IDs は、rows を送り、読んだ行の ID を返します。
func IDs(rows *gorm.DB) ([]int64, error) {
	var ids []int64
	err := rows.Select("id").Scan(&ids).Error
	return ids, err
}

// Built は、rows を、送らずに文にします。
func Built(rows *gorm.DB) *gorm.DB {
	return rows.Session(&gorm.Session{DryRun: true}).Find(&[]Row{})
}

// Text は、rows を送らずに文にし、SQL と引数と、付けるときか文にするときのエラーを返します。
func Text(rows *gorm.DB) (string, []any, error) {
	built := Built(rows)
	return built.Statement.SQL.String(), built.Statement.Vars, built.Error
}

// JoinSQL は、結合が 1 つある同じ FROM に joins を別々に足し、できた FROM の中身をそれぞれ返します。clause.Interface でない句は足しません。
func JoinSQL(joins ...clause.Expression) []string {
	before := append(make([]clause.Join, 0, len(joins)+1), clause.Join{Type: clause.CrossJoin, Table: clause.Table{Name: "before"}})
	statements := make([]*gorm.Statement, len(joins))
	for i, join := range joins {
		statements[i] = &gorm.Statement{Clauses: map[string]clause.Clause{}}
		statements[i].AddClause(clause.From{Tables: []clause.Table{{Name: tableName}}, Joins: before})
		if added, ok := join.(clause.Interface); ok {
			statements[i].AddClause(added)
		}
	}
	got := make([]string, len(joins))
	for i, s := range statements {
		var w written
		s.Clauses["FROM"].Expression.Build(&w)
		got[i] = w.String()
	}
	return got
}

// Bind は、condition で読む文を送らずに組み立て、その引数を返します。
func Bind(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition field.Expr) []any {
	t.Helper()
	built := where(ctx, t, db, condition).Session(&gorm.Session{DryRun: true}).Find(&[]Row{})
	require.NoError(t, built.Error)
	return built.Statement.Vars
}

func where(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition field.Expr) *gorm.DB {
	t.Helper()
	return do(ctx, t, db, condition).UnderlyingDB()
}

func do(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition field.Expr) *gen.DO {
	t.Helper()
	var base gen.DO
	base.UseDB(driver.Gorm(driver.WithQueryName(ctx, "sample.query"), db))
	base.UseModel(&Row{})
	filtered, ok := base.Where(condition).(*gen.DO)
	require.True(t, ok)
	return filtered
}

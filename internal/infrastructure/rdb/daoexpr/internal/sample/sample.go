// Package sample は、daoexpr の部品を試すための、業務に関わらない表を提供します。
package sample

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

const (
	tableName = "samples"

	// 表を作る文は DAO で書けないので、SQL で書きます。
	createSQL = `CREATE TEMPORARY TABLE samples (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    ref UUID,
    amount BIGINT,
    price NUMERIC,
    quantity INTEGER
) ON COMMIT DROP`
)

var (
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
	ID       int64            `gorm:"column:id;primaryKey;autoIncrement:false"`
	Name     string           `gorm:"column:name"`
	Ref      *uuid.UUID       `gorm:"column:ref"`
	Amount   *int64           `gorm:"column:amount"`
	Price    *decimal.Decimal `gorm:"column:price"`
	Quantity *int32           `gorm:"column:quantity"`
}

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

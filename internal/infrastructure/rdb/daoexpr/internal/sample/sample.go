// Package sample は、daoexpr の部品を試すための、業務に関わらない表を提供します。
package sample

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

const (
	tableName = "samples"

	createSQL = `CREATE TEMPORARY TABLE samples (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    ref UUID
) ON COMMIT DROP`
)

var (
	// Name は、NULL の無い文字列の列です。
	Name = field.NewString(tableName, "name")
	// Ref は、NULL になり得る UUID の列です。
	Ref = field.NewValuerNumber[uuid.UUID](tableName, "ref")
)

// Row は、見本の表の 1 行です。
type Row struct {
	ID   int64      `gorm:"column:id;primaryKey;autoIncrement:false"`
	Name string     `gorm:"column:name"`
	Ref  *uuid.UUID `gorm:"column:ref"`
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

// Bind は、condition で読む文を送らずに組み立て、その引数を返します。
func Bind(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition field.Expr) []any {
	t.Helper()
	built := where(ctx, t, db, condition).Session(&gorm.Session{DryRun: true}).Find(&[]Row{})
	require.NoError(t, built.Error)
	return built.Statement.Vars
}

func where(ctx context.Context, t *testing.T, db driver.DatabaseDriver, condition field.Expr) *gorm.DB {
	t.Helper()
	var do gen.DO
	do.UseDB(driver.Gorm(driver.WithQueryName(ctx, "sample.find"), db))
	do.UseModel(&Row{})
	filtered, ok := do.Where(condition).(*gen.DO)
	require.True(t, ok)
	return filtered.UnderlyingDB()
}

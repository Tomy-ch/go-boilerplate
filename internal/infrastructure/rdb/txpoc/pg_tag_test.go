package txpoc_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type (
	taggedRow struct {
		ID      uuid.UUID       `gorm:"column:id;type:uuid;primaryKey"`
		Name    string          `gorm:"column:name;type:character varying(255);not null"`
		Price   decimal.Decimal `gorm:"column:price;type:numeric(38,18);not null"`
		Doc     *string         `gorm:"column:doc;type:jsonb"`
		Data    *[]byte         `gorm:"column:data;type:bytea"`
		Version int32           `gorm:"column:version;type:integer;not null"`
		At      time.Time       `gorm:"column:at;type:timestamp with time zone;not null"`
	}

	untaggedRow struct {
		ID      uuid.UUID       `gorm:"column:id;primaryKey"`
		Name    string          `gorm:"column:name;not null"`
		Price   decimal.Decimal `gorm:"column:price;not null"`
		Doc     *string         `gorm:"column:doc"`
		Data    *[]byte         `gorm:"column:data"`
		Version int32           `gorm:"column:version;not null"`
		At      time.Time       `gorm:"column:at;not null"`
	}
)

type (
	countedConnector struct{ sent *atomic.Int64 }
	countedConn      struct{ sent *atomic.Int64 }
)

type untaggedArrayRow struct {
	ID  uuid.UUID     `gorm:"column:id;primaryKey"`
	IDs *[]*uuid.UUID `gorm:"column:ids"`
}

func (taggedRow) TableName() string { return "tag_probe" }

func (untaggedRow) TableName() string { return "tag_probe" }

func dryRunGorm(t *testing.T) *gorm.DB {
	t.Helper()
	db, _ := countedDryRun(t)
	return db
}

func (c countedConnector) Connect(context.Context) (driver.Conn, error) { return countedConn(c), nil }

func (c countedConnector) Driver() driver.Driver { return hangDriver{} }

func (c countedConn) Prepare(query string) (driver.Stmt, error) {
	c.sent.Add(1)
	return hangConn{}.Prepare(query)
}

func (countedConn) Close() error { return nil }

func (countedConn) Begin() (driver.Tx, error) { return hangTx{}, nil }

// countedDryRun は、組み立てるだけの GORM と、その接続で送ろうとした文の数です。
func countedDryRun(t *testing.T) (*gorm.DB, *atomic.Int64) {
	t.Helper()
	sent := &atomic.Int64{}
	sqlDB := sql.OpenDB(countedConnector{sent: sent})
	t.Cleanup(func() { _ = sqlDB.Close() })
	cfg := txpoc.GormConfig()
	cfg.DryRun, cfg.DisableAutomaticPing = true, true
	db, err := txpoc.OpenGorm(sqlDB, cfg)
	require.NoError(t, err)
	return db, sent
}

// builtStatements は、row の作成・取得・更新・削除・衝突時の更新で組み立てた SQL と bind を返します。DB へは送りません。
func builtStatements(t *testing.T, row, rows any) []any {
	t.Helper()
	db := dryRunGorm(t)
	byID := clause.Eq{Column: clause.Column{Name: "id"}, Value: uuid.UUID{}}
	at := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	price := decimal.FromInt(1)
	var out []any
	for _, tx := range []*gorm.DB{
		db.Create(row),
		db.Where(byID).Find(rows),
		db.Model(row).Where(byID).Updates(map[string]any{"name": "x", "price": price, "doc": nil, "version": 2, "at": at}),
		db.Where(byID).Delete(row),
		db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.Assignments(map[string]any{"version": 2}),
		}, clause.Returning{}).Create(row),
	} {
		require.NoError(t, tx.Error)
		out = append(out, tx.Statement.SQL.String())
		out = append(out, tx.Statement.Vars...)
	}
	return out
}

// columnTypes は、試験の表の列の型です。スキーマの名前は、型の名前から除きます。
func (e *pgEnv) columnTypes(ctx context.Context, t *testing.T) map[string]string {
	t.Helper()
	rows, err := e.admin.Query(ctx, `
SELECT c.relname || '.' || a.attname, replace(format_type(a.atttypid, a.atttypmod), $1 || '.', '')
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
WHERE c.relnamespace = to_regnamespace($1) AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped`, e.schema)
	require.NoError(t, err)
	defer rows.Close()
	types := map[string]string{}
	for rows.Next() {
		var column, dbType string
		require.NoError(t, rows.Scan(&column, &dbType))
		types[column] = dbType
	}
	require.NoError(t, rows.Err())
	return types
}

func TestPgPoCTypeTag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		at := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
		doc := "{}"
		tagged := func(data []byte) *taggedRow { return &taggedRow{Name: "n", Doc: &doc, Data: &data, Version: 1, At: at} }

		t.Run("type タグの有無で、組み立てる SQL と bind は変わらない", func(t *testing.T) {
			t.Parallel()
			data := []byte{0, 1}
			got := builtStatements(t, tagged([]byte{0, 1}), &[]taggedRow{})
			want := builtStatements(t, &untaggedRow{Name: "n", Doc: &doc, Data: &data, Version: 1, At: at}, &[]untaggedRow{})
			assert.Contains(t, want[0], "INSERT INTO")
			assert.Equal(t, want, got)
		})

		t.Run("bytea の値だけが違えば、bind の違いとして見える", func(t *testing.T) {
			t.Parallel()
			got := builtStatements(t, tagged([]byte{0, 1}), &[]taggedRow{})
			other := builtStatements(t, tagged([]byte{0, 2}), &[]taggedRow{})
			assert.Equal(t, got[0], other[0])
			assert.NotEqual(t, got, other)
		})

		t.Run("生成した model の type タグは、DB の列の型と一致する", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			got := map[string]string{}
			for _, m := range []any{
				&model.Outbox{}, &model.RealtimeStreamSequence{}, &model.IdempotencyKey{}, &model.Product{}, &model.ProductImage{},
				&model.User{}, &model.Cart{}, &model.CartItem{}, &model.Purchase{}, &model.PurchaseDetail{}, &model.TypeSample{},
				&model.CopySample{}, &model.ProductStatus{}, &model.ProductCategory{}, &model.PurchaseStatus{}, &model.Coupon{},
			} {
				stmt := &gorm.Statement{DB: dryRunGorm(t)}
				require.NoError(t, stmt.Parse(m))
				for _, f := range stmt.Schema.Fields {
					got[stmt.Schema.Table+"."+f.DBName] = f.TagSettings["TYPE"]
				}
			}
			assert.Equal(t, env.columnTypes(ctx, t), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配列の列は、type タグが無いとモデルを読めない", func(t *testing.T) {
			t.Parallel()
			err := dryRunGorm(t).Create(&untaggedArrayRow{}).Error
			require.ErrorContains(t, err, "invalid field found for struct")
		})
	})
}

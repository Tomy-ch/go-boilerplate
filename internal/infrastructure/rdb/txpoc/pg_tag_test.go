package txpoc_test

import (
	"database/sql"
	"testing"
	"time"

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

type untaggedArrayRow struct {
	ID  uuid.UUID     `gorm:"column:id;primaryKey"`
	IDs *[]*uuid.UUID `gorm:"column:ids"`
}

func (taggedRow) TableName() string { return "tag_probe" }

func (untaggedRow) TableName() string { return "tag_probe" }

func dryRunGorm(t *testing.T) *gorm.DB {
	t.Helper()
	sqlDB := sql.OpenDB(hangConnector{})
	t.Cleanup(func() { _ = sqlDB.Close() })
	cfg := txpoc.GormConfig()
	cfg.DryRun, cfg.DisableAutomaticPing = true, true
	db, err := txpoc.OpenGorm(sqlDB, cfg)
	require.NoError(t, err)
	return db
}

// builtStatements は、row の作成・取得・更新・削除・衝突時の更新で組み立てた SQL と bind を返します。DB へは送りません。
func builtStatements(t *testing.T, row, rows any) []string {
	t.Helper()
	db := dryRunGorm(t)
	byID := clause.Eq{Column: clause.Column{Name: "id"}, Value: uuid.UUID{}}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	price := decimal.FromInt(1)
	var out []string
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
		out = append(out, db.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...), tx.Statement.SQL.String())
	}
	return out
}

func TestPgPoCTypeTag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("type タグの有無で、組み立てる SQL と bind は変わらない", func(t *testing.T) {
			t.Parallel()
			doc, data := "{}", []byte{0, 1}
			at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			got := builtStatements(t,
				&taggedRow{Name: "n", Doc: &doc, Data: &data, Version: 1, At: at}, &[]taggedRow{})
			want := builtStatements(t,
				&untaggedRow{Name: "n", Doc: &doc, Data: &data, Version: 1, At: at}, &[]untaggedRow{})
			assert.Contains(t, want[1], "INSERT INTO")
			assert.Equal(t, want, got)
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

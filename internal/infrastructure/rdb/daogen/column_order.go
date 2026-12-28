package daogen

import (
	"cmp"
	"slices"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
)

type orderedDialector struct {
	gorm.Dialector
}

type orderedMigrator struct {
	gorm.Migrator

	db *gorm.DB
}

// WithColumnOrder は、db と同じ接続を使い、表の列を定義した順に返す DB を返します。db は変えません。
// GORM の PostgreSQL の Migrator は列の順を指定せずに読むため、そのままでは生成物の並びが DB の状態で変わります。
func WithColumnOrder(db *gorm.DB) *gorm.DB {
	ordered := db.Session(&gorm.Session{NewDB: true})
	ordered.Dialector = orderedDialector{Dialector: db.Dialector}
	return ordered
}

func (d orderedDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return orderedMigrator{Migrator: d.Dialector.Migrator(db), db: db}
}

// ColumnTypes は、既定のスキーマにある table という名前の表の列を、定義した順に返します。
func (m orderedMigrator) ColumnTypes(table any) ([]gorm.ColumnType, error) {
	columns, err := m.Migrator.ColumnTypes(table)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := m.db.Raw(`SELECT column_name FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name = ? ORDER BY ordinal_position`, table).Scan(&names).Error; err != nil {
		return nil, xerrors.Wrap(err, "failed to read column order")
	}
	positions := make(map[string]int, len(names))
	for i, name := range names {
		positions[name] = i
	}
	slices.SortStableFunc(columns, func(a, b gorm.ColumnType) int {
		return cmp.Compare(positions[a.Name()], positions[b.Name()])
	})
	return columns, nil
}

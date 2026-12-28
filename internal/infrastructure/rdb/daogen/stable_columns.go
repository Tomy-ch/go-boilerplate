package daogen

import (
	"cmp"
	"fmt"
	"slices"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
)

var errUnknownColumn = xerrors.New("a column is not in the current schema")

type stableDialector struct {
	gorm.Dialector
}

type stableMigrator struct {
	gorm.Migrator

	db *gorm.DB
}

// WithStableColumns は、db と同じ接続を使い、表の列を定義した順に 1 つずつ返す、生成用の DB を返します。db は変えません。
func WithStableColumns(db *gorm.DB) *gorm.DB {
	stable := db.Session(&gorm.Session{NewDB: true})
	stable.Dialector = stableDialector{Dialector: db.Dialector}
	return stable
}

func (d stableDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return stableMigrator{Migrator: d.Dialector.Migrator(db), db: db}
}

// ColumnTypes は、既定のスキーマの表の列を返します。table は、スキーマの付かない表の名前です。
func (m stableMigrator) ColumnTypes(table any) ([]gorm.ColumnType, error) {
	// PostgreSQL の Migrator は、列の順を指定しない。型は名前だけで pg_type と突き合わせるので、
	// 同名の型を持つスキーマがほかにあると、その数だけ同じ列を返す。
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
	for _, column := range columns {
		if _, ok := positions[column.Name()]; !ok {
			return nil, xerrors.Wrap(errUnknownColumn, fmt.Sprintf("%v.%s", table, column.Name()))
		}
	}
	slices.SortStableFunc(columns, func(a, b gorm.ColumnType) int {
		return cmp.Compare(positions[a.Name()], positions[b.Name()])
	})
	return slices.CompactFunc(columns, func(a, b gorm.ColumnType) bool { return a.Name() == b.Name() }), nil
}

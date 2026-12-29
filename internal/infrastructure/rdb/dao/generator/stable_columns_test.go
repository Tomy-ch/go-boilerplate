package generator

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/migrator"
)

const stableColumnsDDL = "CREATE TABLE a (b int, c uuid PRIMARY KEY, a text, d timestamptz)"

type shuffledDialector struct{ gorm.Dialector }

type shuffledMigrator struct{ gorm.Migrator }

type fixedMigrator struct {
	gorm.Migrator

	columns []migrator.ColumnType
}

func (d shuffledDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return shuffledMigrator{Migrator: d.Dialector.Migrator(db)}
}

func (m shuffledMigrator) ColumnTypes(table any) ([]gorm.ColumnType, error) {
	columns, err := m.Migrator.ColumnTypes(table)
	slices.SortStableFunc(columns, func(a, b gorm.ColumnType) int { return strings.Compare(b.Name(), a.Name()) })
	return columns, err
}

func (m fixedMigrator) ColumnTypes(any) ([]gorm.ColumnType, error) {
	columns := make([]gorm.ColumnType, len(m.columns))
	for i, column := range m.columns {
		columns[i] = column
	}
	return columns, nil
}

func namedColumns(names ...string) []migrator.ColumnType {
	columns := make([]migrator.ColumnType, len(names))
	for i, name := range names {
		columns[i].NameValue = sql.NullString{String: name, Valid: true}
	}
	return columns
}

func columnNames(t *testing.T, m gorm.Migrator, table string) []string {
	t.Helper()
	columns, err := m.ColumnTypes(table)
	require.NoError(t, err)
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Name()
	}
	return names
}

func TestWithStableColumns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列が名前の逆順で返っても、定義した順にし、元の DB は変えない", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, stableColumnsDDL)
			db.Dialector = shuffledDialector{Dialector: db.Dialector}

			stable := WithStableColumns(db)

			assert.Equal(t, []string{"b", "c", "a", "d"}, columnNames(t, stable.Migrator(), "a"))
			assert.Equal(t, []string{"d", "c", "b", "a"}, slices.Compact(columnNames(t, db.Migrator(), "a")))
		})
	})
}

func Test_stableDialector_Migrator(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の読み取りのほかは、元の Migrator に任せる", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, stableColumnsDDL)

			got := stableDialector{Dialector: db.Dialector}.Migrator(db)

			assert.True(t, got.HasTable("a"))
			assert.False(t, got.HasTable("b"))
		})
	})
}

func Test_stableMigrator_ColumnTypes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中の列を消して足した表でも、定義した順に返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, stableColumnsDDL+"; ALTER TABLE a DROP COLUMN c; ALTER TABLE a ADD COLUMN c int")

			got := columnNames(t, stableMigrator{Migrator: fixedMigrator{columns: namedColumns("c", "d", "a", "b")}, db: db}, "a")

			assert.Equal(t, []string{"b", "a", "d", "c"}, got)
		})

		t.Run("同じ列が離れて重なっていれば、先に返った方だけを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, stableColumnsDDL)

			columns := namedColumns("a", "b", "a", "b")
			for i := range 2 {
				columns[i].PrimaryKeyValue = sql.NullBool{Bool: true, Valid: true}
			}

			got, err := stableMigrator{Migrator: fixedMigrator{columns: columns}, db: db}.ColumnTypes("a")

			require.NoError(t, err)
			assert.Equal(t, []gorm.ColumnType{columns[1], columns[0]}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無ければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := WithStableColumns(newSchema(t, "")).Migrator().ColumnTypes("a")
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "42P01", pgErr.Code)
		})

		t.Run("列の順を読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			m := stableMigrator{Migrator: fixedMigrator{}, db: newSchema(t, "").WithContext(ctx)}

			_, err := m.ColumnTypes("a")

			require.ErrorIs(t, err, context.Canceled)
		})

		t.Run("既定のスキーマの表に無い列が返れば、エラーを返す", func(t *testing.T) {
			t.Parallel()
			m := stableMigrator{Migrator: fixedMigrator{columns: namedColumns("b", "unknown")}, db: newSchema(t, stableColumnsDDL)}

			_, err := m.ColumnTypes("a")

			require.ErrorIs(t, err, errUnknownColumn)
			assert.Contains(t, err.Error(), "a.unknown")
		})
	})
}

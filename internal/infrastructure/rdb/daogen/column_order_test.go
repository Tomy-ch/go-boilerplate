package daogen

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const columnOrderDDL = "CREATE TABLE a (b int, c uuid PRIMARY KEY, a text, d timestamptz)"

// reversedDialector は、表の列を定義と逆の順に返します。DB の返す順は統計などで変わるため、決まった順で確かめるときに使います。
type reversedDialector struct{ gorm.Dialector }

type reversedMigrator struct{ gorm.Migrator }

func (d reversedDialector) Migrator(db *gorm.DB) gorm.Migrator {
	ordered := orderedDialector{Dialector: d.Dialector}
	return reversedMigrator{Migrator: ordered.Migrator(db)}
}

func (m reversedMigrator) ColumnTypes(table any) ([]gorm.ColumnType, error) {
	columns, err := m.Migrator.ColumnTypes(table)
	slices.Reverse(columns)
	return columns, err
}

type noColumnsMigrator struct{ gorm.Migrator }

func (noColumnsMigrator) ColumnTypes(any) ([]gorm.ColumnType, error) { return nil, nil }

func columnNames(t *testing.T, db *gorm.DB, table string) []string {
	t.Helper()
	columns, err := db.Migrator().ColumnTypes(table)
	require.NoError(t, err)
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Name()
	}
	return names
}

func TestWithColumnOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列が逆の順で返っても、定義した順にし、元の DB は変えない", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, columnOrderDDL)
			db.Dialector = reversedDialector{Dialector: db.Dialector}

			ordered := WithColumnOrder(db)

			assert.Equal(t, []string{"b", "c", "a", "d"}, columnNames(t, ordered, "a"))
			assert.Equal(t, []string{"d", "a", "c", "b"}, columnNames(t, db, "a"))
		})
	})
}

func Test_orderedDialector_Migrator(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の順のほかは、元の Migrator に任せる", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, columnOrderDDL)

			got := orderedDialector{Dialector: db.Dialector}.Migrator(db)

			assert.True(t, got.HasTable("a"))
			assert.False(t, got.HasTable("b"))
		})
	})
}

func Test_orderedMigrator_ColumnTypes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中の列を消して足した表でも、定義した順に返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, columnOrderDDL+"; ALTER TABLE a DROP COLUMN c; ALTER TABLE a ADD COLUMN c int")
			db.Dialector = reversedDialector{Dialector: db.Dialector}

			assert.Equal(t, []string{"b", "a", "d", "c"}, columnNames(t, WithColumnOrder(db), "a"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列を読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")

			_, err := WithColumnOrder(db).Migrator().ColumnTypes("a")

			require.ErrorContains(t, err, "does not exist")
		})

		t.Run("列の順を読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			closeDB(db)

			_, err := orderedMigrator{Migrator: noColumnsMigrator{}, db: db}.ColumnTypes("a")

			require.ErrorContains(t, err, "failed to read column order")
		})
	})
}

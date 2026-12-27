package txpoc

import (
	"bytes"
	"context"
	"crypto/rand"
	"testing"
	"testing/fstest"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newInternalDriver(t *testing.T) driver.DatabaseDriver {
	t.Helper()
	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	dbCfg := config.NewDatabaseConfig(cfg)
	drv, err := driver.NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
	require.NoError(t, err)
	t.Cleanup(func() { _ = drv.Close() })
	return drv
}

func schemaExists(t *testing.T, db driver.DatabaseDriver, schema string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.QueryRow(context.Background(),
		"SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", schema).Scan(&ok))
	return ok
}

func TestNewSchemaName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("txpoc_ と 16 桁の 16 進で名前を作る", func(t *testing.T) {
			t.Parallel()
			name, err := NewSchemaName(bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6, 0xff}))
			require.NoError(t, err)
			assert.Equal(t, "txpoc_00010203040506ff", name)
			assert.Regexp(t, isolatedSchemaPattern, name)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("乱数が足りなければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := NewSchemaName(bytes.NewReader([]byte{1, 2}))
			require.Error(t, err)
		})
	})
}

func TestCreateIsolatedSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("専用スキーマを作り、public のコアテーブルを制約ごと複製する", func(t *testing.T) {
			t.Parallel()
			db := newInternalDriver(t)
			schema, err := NewSchemaName(rand.Reader)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, DropIsolatedSchema(context.Background(), db, schema)) })

			require.NoError(t, CreateIsolatedSchema(context.Background(), db, schema, CoreTables))

			var constraints int
			require.NoError(t, db.QueryRow(context.Background(),
				`SELECT count(*) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace WHERE n.nspname = $1`,
				schema).Scan(&constraints))
			assert.GreaterOrEqual(t, constraints, 6)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("測定用の形でない名前では何もしない", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, CreateIsolatedSchema(context.Background(), nil, "public", CoreTables), ErrNotMeasurementSchema)
		})

		t.Run("複製元のテーブルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			db := newInternalDriver(t)
			schema, err := NewSchemaName(rand.Reader)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, DropIsolatedSchema(context.Background(), db, schema)) })

			err = CreateIsolatedSchema(context.Background(), db, schema, []string{"txpoc_no_such_table"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to copy table")
		})

		t.Run("同じ名前のスキーマが既にあれば失敗する", func(t *testing.T) {
			t.Parallel()
			db := newInternalDriver(t)
			schema, err := NewSchemaName(rand.Reader)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, DropIsolatedSchema(context.Background(), db, schema)) })
			require.NoError(t, CreateIsolatedSchema(context.Background(), db, schema, nil))

			err = CreateIsolatedSchema(context.Background(), db, schema, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to create schema")
		})
	})
}

func TestDropIsolatedSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した専用スキーマだけを消す", func(t *testing.T) {
			t.Parallel()
			db := newInternalDriver(t)
			target, err := NewSchemaName(rand.Reader)
			require.NoError(t, err)
			other, err := NewSchemaName(rand.Reader)
			require.NoError(t, err)
			require.NoError(t, CreateIsolatedSchema(context.Background(), db, target, nil))
			require.NoError(t, CreateIsolatedSchema(context.Background(), db, other, nil))
			t.Cleanup(func() { require.NoError(t, DropIsolatedSchema(context.Background(), db, other)) })

			require.NoError(t, DropIsolatedSchema(context.Background(), db, target))

			assert.False(t, schemaExists(t, db, target))
			assert.True(t, schemaExists(t, db, other))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"public", "txpoc_", "txpoc_ABCDEF0123456789", "txpoc_0123456789abcdef_x"} {
			t.Run(name+" は消さない", func(t *testing.T) {
				t.Parallel()
				require.ErrorIs(t, DropIsolatedSchema(context.Background(), nil, name), ErrNotMeasurementSchema)
			})
		}

		t.Run("DB が使えなければ失敗する", func(t *testing.T) {
			t.Parallel()
			db := newInternalDriver(t)
			require.NoError(t, db.Close())
			err := DropIsolatedSchema(context.Background(), db, "txpoc_0123456789abcdef")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to drop schema")
		})
	})
}

func Test_extractFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 ファイルの名前付き問合せを表示用の経路で返す", func(t *testing.T) {
			t.Parallel()
			fsys := fstest.MapFS{"system_cqrs/o/x.sql": {Data: []byte("SELECT 0;\n-- name: A :exec\nSELECT 1;\n")}}

			got, err := extractFile(fsys, "system_cqrs/o/x.sql", "database/dml/system_cqrs/o/x.sql")
			require.NoError(t, err)
			assert.Equal(t, []LedgerEntry{{
				File: "database/dml/system_cqrs/o/x.sql", Name: "A", Kind: ":exec", Area: "system_cqrs", Category: "M2",
			}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := extractFile(fstest.MapFS{}, "missing.sql", "missing.sql")
			require.Error(t, err)
		})
	})
}

package daogen

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/daogen"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	committedDir = "../gen"
	genImport    = "go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/"
	oldOutput    = "package query\n"
	otherOutput  = "package query // generator does not produce this file\n"
)

func testDBConfig(t *testing.T, edits ...func(*config.Loader)) *config.DatabaseConfig {
	t.Helper()
	edits = append([]func(*config.Loader){
		func(in *config.Loader) { in.Database.Host = "localhost" },
	}, edits...)
	return config.NewDatabaseConfig(config.MockConfigForTest(t, edits...))
}

func newOutputModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := pkgfs.OS{}
	require.NoError(t, files.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/dao\n\ngo 1.27\n"), 0o600))
	require.NoError(t, files.MkdirAll(filepath.Join(dir, queryPackage), 0o750))
	require.NoError(t, files.WriteFile(filepath.Join(dir, queryPackage, "outbox.gen.go"), []byte(oldOutput), 0o600))
	require.NoError(t, files.WriteFile(filepath.Join(dir, queryPackage, "other.gen.go"), []byte(otherOutput), 0o600))
	return dir
}

func outputs(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := pkgfs.OS{}
	paths, err := files.Glob(filepath.Join(dir, "*", "*.go"))
	require.NoError(t, err)
	got := make(map[string]string, len(paths))
	for _, path := range paths {
		b, err := files.ReadFile(path)
		require.NoError(t, err)
		name, err := filepath.Rel(dir, path)
		require.NoError(t, err)
		got[name] = string(b)
	}
	return got
}

func requireRegenerated(t *testing.T, committed, importPath, dir string) {
	t.Helper()
	want := outputs(t, committed)
	require.NotEmpty(t, want)
	for name, code := range want {
		want[name] = strings.ReplaceAll(code, importPath, "example.test/dao/")
	}
	want[filepath.Join(queryPackage, "other.gen.go")] = otherOutput
	assert.Equal(t, want, outputs(t, dir))
}

func requireUntouched(t *testing.T, dir string) {
	t.Helper()
	assert.Equal(t, map[string]string{
		filepath.Join(queryPackage, "outbox.gen.go"): oldOutput,
		filepath.Join(queryPackage, "other.gen.go"):  otherOutput,
	}, outputs(t, dir))
}

func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("照合した DB から model と query を上書きする", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t)

			require.NoError(t, Run(dbCfg.DBName(), dbCfg, dir))

			requireRegenerated(t, committedDir, genImport, dir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続した DB の名前が違えば生成先に触れない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			require.ErrorIs(t, Run("other", testDBConfig(t), dir), dbguard.ErrTargetMismatch)
			requireUntouched(t, dir)
		})

		t.Run("ローカルでも CI でもないホストなら生成先に触れない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Host = "db.example.test" })
			require.ErrorIs(t, Run(dbCfg.DBName(), dbCfg, dir), dbguard.ErrTargetHost)
			requireUntouched(t, dir)
		})

		t.Run("DB に接続できなければ生成先に触れない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = "no_such_db" })
			require.ErrorIs(t, Run("no_such_db", dbCfg, dir), ErrOpen)
			requireUntouched(t, dir)
		})
	})
}

func Test_openVerified(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("照合した DB に接続して返す", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t)
			db, err := openVerified(dbCfg.DBName(), dbCfg)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			require.NoError(t, db.Exec("SELECT 1").Error)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可していないホストには接続しない", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Host = "db.example.test" })
			db, err := openVerified(dbCfg.DBName(), dbCfg)
			require.ErrorIs(t, err, dbguard.ErrTargetHost)
			assert.Nil(t, db)
		})

		t.Run("DB に接続できなければ ErrOpen を返す", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = "no_such_db" })
			db, err := openVerified("no_such_db", dbCfg)
			require.ErrorIs(t, err, ErrOpen)
			assert.Nil(t, db)
		})

		t.Run("名前の違う DB なら返さない", func(t *testing.T) {
			t.Parallel()
			db, err := openVerified("other", testDBConfig(t))
			require.ErrorIs(t, err, dbguard.ErrTargetMismatch)
			assert.Nil(t, db)
		})
	})
}

func Test_verifyConnected(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続した DB の名前が一致すれば成功する", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t)
			db, err := open(dbCfg, publicSchema)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			require.NoError(t, verifyConnected(db, dbCfg.DBName()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が違えば ErrTargetMismatch を返す", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t), publicSchema)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			require.ErrorIs(t, verifyConnected(db, "other"), dbguard.ErrTargetMismatch)
		})

		t.Run("名前を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t), publicSchema)
			require.NoError(t, err)
			closeDB(db)
			require.ErrorContains(t, verifyConnected(db, "any"), "failed to read current database")
		})
	})
}

func Test_open(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("public だけを検索経路にして接続する", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t), publicSchema)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			var path string
			require.NoError(t, db.Raw("SHOW search_path").Scan(&path).Error)
			assert.Equal(t, "public", path)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続に失敗したら、接続先の情報を含まない ErrOpen を返す", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = "no_such_db" })
			db, err := open(dbCfg, publicSchema)
			require.ErrorIs(t, err, ErrOpen)
			assert.NotContains(t, err.Error(), "no_such_db")
			assert.Nil(t, db)
		})
	})
}

func Test_closeDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた後は使えない", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t), publicSchema)
			require.NoError(t, err)
			closeDB(db)
			require.ErrorContains(t, db.Exec("SELECT 1").Error, "database is closed")
		})
	})
}

// reversedDialector は、包んだ Dialector の返す列を、逆の順に返します。
type reversedDialector struct{ gorm.Dialector }

type reversedMigrator struct{ gorm.Migrator }

func (d reversedDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return reversedMigrator{Migrator: d.Dialector.Migrator(db)}
}

func (m reversedMigrator) ColumnTypes(table any) ([]gorm.ColumnType, error) {
	columns, err := m.Migrator.ColumnTypes(table)
	slices.Reverse(columns)
	return columns, err
}

func Test_generate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つのコアテーブルの model と query を作り直す", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t), publicSchema)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			dir := newOutputModule(t)

			generate(db, dir)

			requireRegenerated(t, committedDir, genImport, dir)
		})

		t.Run("列が逆の順で返っても、同じ生成物になる", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t), publicSchema)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			db.Dialector = reversedDialector{Dialector: daogen.WithColumnOrder(db).Dialector}
			dir := newOutputModule(t)

			generate(db, dir)

			requireRegenerated(t, committedDir, genImport, dir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象のテーブルが無ければ、既存の生成物に触れずに panic する", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = "postgres" })
			db, err := open(dbCfg, publicSchema)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			dir := newOutputModule(t)

			assert.Panics(t, func() { generate(db, dir) })

			requireUntouched(t, dir)
		})
	})
}

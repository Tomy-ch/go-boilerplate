package daogen

import (
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	committedDir     = "../gen"
	committedFromTop = "internal/infrastructure/rdb/gormpoc/gen"
	oldOutput        = "package query\n"
	otherOutput      = "package query // generator does not produce this file\n"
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

func requireRegenerated(t *testing.T, committed, dir string) {
	t.Helper()
	want := outputs(t, committed)
	require.NotEmpty(t, want)
	for name, code := range want {
		want[name] = strings.ReplaceAll(code, "go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/", "example.test/dao/")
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

func targetEnv(dbTest, dbNameTest string) func(string) string {
	return func(key string) string {
		return map[string]string{"GORMPOC_DB_TEST": dbTest, "GORMPOC_DB_NAME_TEST": dbNameTest}[key]
	}
}

//nolint:paralleltest // Run は設定の読み込みでプロセスの環境変数を変える
func TestRun(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)
	name := testDBConfig(t).DBName()

	t.Run("正常系", func(t *testing.T) {
		t.Run("照合した DB から model と query を上書きする", func(t *testing.T) {
			dir := newOutputModule(t)

			require.NoError(t, Run(targetEnv(name, name), dir))

			requireRegenerated(t, committedFromTop, dir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("2 つの DB 名が違えば生成先に触れない", func(t *testing.T) {
			dir := newOutputModule(t)
			require.ErrorIs(t, Run(targetEnv(name, "other"), dir), dbguard.ErrTargetMismatch)
			requireUntouched(t, dir)
		})

		t.Run("ローカルでも CI でもないホストなら生成先に触れない", func(t *testing.T) {
			t.Setenv("DB_HOST", "db.example.test")
			dir := newOutputModule(t)
			require.ErrorIs(t, Run(targetEnv(name, name), dir), dbguard.ErrTargetHost)
			requireUntouched(t, dir)
		})

		t.Run("設定が不正なら ErrConfig", func(t *testing.T) {
			t.Setenv("DB_PORT", "not-a-port")
			require.ErrorIs(t, Run(targetEnv(name, name), t.TempDir()), ErrConfig)
		})

		t.Run("DB に接続できなければ生成先に触れない", func(t *testing.T) {
			dir := newOutputModule(t)
			require.ErrorIs(t, Run(targetEnv("no_such_db", "no_such_db"), dir), ErrOpen)
			requireUntouched(t, dir)
		})
	})
}

func Test_loadConfig(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	t.Run("正常系", func(t *testing.T) {
		t.Run("DB 名だけを差し替え、環境変数は元に戻す", func(t *testing.T) {
			t.Setenv("DB_NAME", "before")
			dbCfg, err := loadConfig("target_db")
			require.NoError(t, err)
			assert.Equal(t, "target_db", dbCfg.DBName())
			cfg, err := config.New()
			require.NoError(t, err)
			assert.Equal(t, "before", config.NewDatabaseConfig(cfg).DBName())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗しても設定の値をエラーに含めない", func(t *testing.T) {
			t.Setenv("DB_PORT", "not-a-port")
			_, err := loadConfig("target_db")
			require.ErrorIs(t, err, ErrConfig)
			assert.NotContains(t, err.Error(), "not-a-port")
		})
	})
}

func Test_open(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("public だけを検索経路にして接続する", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t))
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
			db, err := open(dbCfg)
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
			db, err := open(testDBConfig(t))
			require.NoError(t, err)
			closeDB(db)
			require.ErrorContains(t, db.Exec("SELECT 1").Error, "database is closed")
		})
	})
}

func Test_generate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つのコアテーブルの model と query を作り直す", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t))
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			dir := newOutputModule(t)

			generate(db, dir)

			requireRegenerated(t, committedDir, dir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象のテーブルが無ければ、既存の生成物に触れずに panic する", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = "postgres" })
			db, err := open(dbCfg)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			dir := newOutputModule(t)

			assert.Panics(t, func() { generate(db, dir) })

			requireUntouched(t, dir)
		})
	})
}

package daogen

import (
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const committedDir = "../gen"

func testDBConfig(t *testing.T) *config.DatabaseConfig {
	t.Helper()
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	dbCfg.SetDatabaseHost(t, "localhost")
	return dbCfg
}

func newOutputModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/dao\n\ngo 1.27\n"), 0o600))
	stale := filepath.Join(dir, queryPackage, "stale.gen.go")
	require.NoError(t, os.MkdirAll(filepath.Dir(stale), 0o750))
	require.NoError(t, os.WriteFile(stale, []byte("package query\n"), 0o600))
	return dir
}

func fileNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func requireRegenerated(t *testing.T, dir string) {
	t.Helper()
	assert.Equal(t, fileNames(t, filepath.Join(committedDir, modelPackage)), fileNames(t, filepath.Join(dir, modelPackage)))
	assert.Equal(t, fileNames(t, filepath.Join(committedDir, queryPackage)), fileNames(t, filepath.Join(dir, queryPackage)))
	want, err := os.ReadFile(filepath.Join(committedDir, modelPackage, "outbox.gen.go"))
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(dir, modelPackage, "outbox.gen.go"))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func targetEnv(dbTest, dbNameTest string) func(string) string {
	return func(key string) string {
		return map[string]string{"GORMPOC_DB_TEST": dbTest, "GORMPOC_DB_NAME_TEST": dbNameTest}[key]
	}
}

//nolint:paralleltest // Run は設定の読み込みでプロセスの環境変数を変える
func TestRun(t *testing.T) {
	name := testDBConfig(t).DBName()

	t.Run("正常系", func(t *testing.T) {
		t.Run("照合した DB から model と query を作り直し、古い生成物を残さない", func(t *testing.T) {
			t.Setenv("DB_HOST", "localhost")
			dir := newOutputModule(t)

			require.NoError(t, Run(targetEnv(name, name), dir))

			requireRegenerated(t, dir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("2 つの DB 名が違えば生成先に触れない", func(t *testing.T) {
			dir := newOutputModule(t)
			require.ErrorIs(t, Run(targetEnv(name, "other"), dir), dbguard.ErrTargetMismatch)
			assert.Equal(t, []string{"stale.gen.go"}, fileNames(t, filepath.Join(dir, queryPackage)))
		})

		t.Run("ローカルでも CI でもないホストなら生成先に触れない", func(t *testing.T) {
			t.Setenv("DB_HOST", "db.example.test")
			dir := newOutputModule(t)
			require.ErrorIs(t, Run(targetEnv(name, name), dir), dbguard.ErrTargetHost)
			assert.Equal(t, []string{"stale.gen.go"}, fileNames(t, filepath.Join(dir, queryPackage)))
		})

		t.Run("設定が不正なら ErrConfig", func(t *testing.T) {
			t.Setenv("DB_PORT", "not-a-port")
			require.ErrorIs(t, Run(targetEnv(name, name), t.TempDir()), ErrConfig)
		})

		t.Run("DB に接続できなければ生成先に触れない", func(t *testing.T) {
			t.Setenv("DB_HOST", "localhost")
			dir := newOutputModule(t)
			require.ErrorIs(t, Run(targetEnv("no_such_db", "no_such_db"), dir), ErrOpen)
			assert.Equal(t, []string{"stale.gen.go"}, fileNames(t, filepath.Join(dir, queryPackage)))
		})
	})
}

//nolint:paralleltest // 設定の読み込みでプロセスの環境変数を変える
func Test_loadConfig(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("DB 名だけを差し替え、環境変数は元に戻す", func(t *testing.T) {
			t.Setenv("DB_NAME", "before")
			dbCfg, err := loadConfig("target_db")
			require.NoError(t, err)
			assert.Equal(t, "target_db", dbCfg.DBName())
			assert.Equal(t, "before", os.Getenv("DB_NAME"))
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
			dbCfg := testDBConfig(t)
			dbCfg.SetDatabaseName(t, "no_such_db")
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
			assert.ErrorContains(t, db.Exec("SELECT 1").Error, "database is closed")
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

			require.NoError(t, generate(db, dir))

			requireRegenerated(t, dir)
			code, err := os.ReadFile(filepath.Join(dir, queryPackage, "outbox.gen.go"))
			require.NoError(t, err)
			assert.Contains(t, string(code), `"example.test/dao/model"`)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成先を空にできなければ生成しない", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, generate(nil, "\x00"), "failed to empty output directory")
		})
	})
}

package main

import (
	"bytes"
	"os"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errGenerate = xerrors.New("generate failed")

type generateCall struct {
	name   string
	dbName string
	outDir string
}

func targetEnv(dbTest, dbNameTest string) func(string) string {
	return func(key string) string {
		return map[string]string{"GORMPOC_DB_TEST": dbTest, "GORMPOC_DB_NAME_TEST": dbNameTest}[key]
	}
}

func recordCalls(calls *[]generateCall, err error) generator {
	return func(name string, dbCfg *config.DatabaseConfig, outDir string) error {
		*calls = append(*calls, generateCall{name: name, dbName: dbCfg.DBName(), outDir: outDir})
		return err
	}
}

//nolint:paralleltest // 設定の読み込みがプロセスの環境変数を変える
func Test_run(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	t.Run("正常系", func(t *testing.T) {
		t.Run("生成できれば何も書かずに 0 を返す", func(t *testing.T) {
			var calls []generateCall
			var stderr bytes.Buffer
			assert.Equal(t, 0, run(targetEnv("wt1_test", "wt1_test"), &stderr, recordCalls(&calls, nil)))
			assert.Len(t, calls, 1)
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗したら理由を書いて 1 を返す", func(t *testing.T) {
			var calls []generateCall
			var stderr bytes.Buffer
			assert.Equal(t, 1, run(targetEnv("wt1_test", "wt1_test"), &stderr, recordCalls(&calls, errGenerate)))
			assert.Equal(t, "generate failed\n", stderr.String())
		})
	})
}

//nolint:paralleltest // 設定の読み込みがプロセスの環境変数を変える
func Test_generateFromEnv(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	t.Run("正常系", func(t *testing.T) {
		t.Run("指定された DB の設定で、コミットする場所へ 1 回だけ生成する", func(t *testing.T) {
			var calls []generateCall
			require.NoError(t, generateFromEnv(targetEnv("wt1_test", "wt1_test"), recordCalls(&calls, nil)))
			assert.Equal(t, []generateCall{{
				name: "wt1_test", dbName: "wt1_test", outDir: "internal/infrastructure/rdb/gormpoc/gen",
			}}, calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("2 つの DB 名が違えば生成しない", func(t *testing.T) {
			var calls []generateCall
			err := generateFromEnv(targetEnv("wt1_test", "wt2_test"), recordCalls(&calls, nil))
			require.ErrorIs(t, err, dbguard.ErrTargetMismatch)
			assert.Empty(t, calls)
		})

		t.Run("設定が不正なら生成しない", func(t *testing.T) {
			t.Setenv("DB_PORT", "not-a-port")
			var calls []generateCall
			err := generateFromEnv(targetEnv("wt1_test", "wt1_test"), recordCalls(&calls, nil))
			require.ErrorIs(t, err, errConfig)
			assert.Empty(t, calls)
		})

		t.Run("生成の失敗を返す", func(t *testing.T) {
			var calls []generateCall
			err := generateFromEnv(targetEnv("wt1_test", "wt1_test"), recordCalls(&calls, errGenerate))
			require.ErrorIs(t, err, errGenerate)
		})
	})
}

//nolint:paralleltest // 設定の読み込みがプロセスの環境変数を変える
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

		t.Run("無い値は埋め込みの設定で補い、実行時に渡された値は変えない", func(t *testing.T) {
			t.Setenv("DB_PORT", "15432")
			t.Setenv("DB_HOST", "")
			require.NoError(t, os.Unsetenv("DB_HOST"))
			dbCfg, err := loadConfig("target_db")
			require.NoError(t, err)
			assert.NotEmpty(t, dbCfg.Host())
			assert.Equal(t, 15432, dbCfg.Port())
		})

		t.Run("元が未設定なら、読み込んだ後も未設定に戻す", func(t *testing.T) {
			t.Setenv("DB_NAME", "")
			require.NoError(t, os.Unsetenv("DB_NAME"))
			_, err := loadConfig("target_db")
			require.NoError(t, err)
			_, set := os.LookupEnv("DB_NAME")
			assert.False(t, set)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗しても設定の値をエラーに含めない", func(t *testing.T) {
			t.Setenv("DB_PORT", "not-a-port")
			_, err := loadConfig("target_db")
			require.ErrorIs(t, err, errConfig)
			assert.NotContains(t, err.Error(), "not-a-port")
		})

		t.Run("設定が不正でも、環境変数は元に戻す", func(t *testing.T) {
			t.Setenv("DB_NAME", "before")
			t.Setenv("DB_PORT", "not-a-port")
			_, err := loadConfig("target_db")
			require.ErrorIs(t, err, errConfig)
			assert.Equal(t, "before", os.Getenv("DB_NAME"))
		})

		t.Run("環境変数に入れられない DB 名は失敗する", func(t *testing.T) {
			_, err := loadConfig("bad\x00name")
			require.ErrorIs(t, err, errConfig)
		})
	})
}

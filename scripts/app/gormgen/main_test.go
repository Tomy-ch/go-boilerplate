package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	errGenerate = xerrors.New("generate failed")
	errRead     = xerrors.New("read failed")
)

type generateCall struct {
	name   string
	dbName string
	outDir string
}

func targetEnv(dbNameTest string) func(string) string {
	return func(key string) string {
		return map[string]string{"GORMPOC_DB_TEST": "wt1_test", "GORMPOC_DB_NAME_TEST": dbNameTest}[key]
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
			assert.Equal(t, 0, run(targetEnv("wt1_test"), &stderr, recordCalls(&calls, nil)))
			assert.Len(t, calls, 1)
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗したら理由を書いて 1 を返す", func(t *testing.T) {
			var calls []generateCall
			var stderr bytes.Buffer
			assert.Equal(t, 1, run(targetEnv("wt1_test"), &stderr, recordCalls(&calls, errGenerate)))
			assert.Equal(t, "generate failed\n", stderr.String())
		})
	})
}

func Test_selectGenerator(t *testing.T) {
	t.Parallel()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Name = "target_db" }))
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	echo := func(name string) ([]byte, error) {
		if name == "" {
			return nil, errGenerate
		}
		return []byte(name + ";"), nil
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行き先の指定が無ければ、コアの表と pg の表を生成する", func(t *testing.T) {
			t.Parallel()
			var calls []generateCall
			pg := func(_ io.Reader, name string, dbCfg *config.DatabaseConfig, outDir, _ string) error {
				return recordCalls(&calls, nil)(name, dbCfg, outDir)
			}
			require.NoError(t, selectGenerator(env(nil), recordCalls(&calls, nil), pg, echo)("target_db", dbCfg, "out"))
			assert.Len(t, calls, 2)
		})

		t.Run("行き先の指定があれば、列を落とした表だけをそこへ生成する", func(t *testing.T) {
			t.Parallel()
			var core, calls []generateCall
			var gotDDL string
			pg := func(_ io.Reader, name string, dbCfg *config.DatabaseConfig, outDir, ddl string) error {
				gotDDL = ddl
				return recordCalls(&calls, nil)(name, dbCfg, outDir)
			}
			out := t.TempDir()
			getenv := env(map[string]string{droppedOutEnv: out})
			require.NoError(t, selectGenerator(getenv, recordCalls(&core, nil), pg, echo)("target_db", dbCfg, t.TempDir()))
			assert.Empty(t, core)
			assert.Equal(t, []generateCall{{name: "target_db", dbName: "target_db", outDir: out}}, calls)
			assert.Equal(t, pgSchema+";"+pgDropColumn+";", gotDDL)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行き先が commit する場所の中なら、生成しない", func(t *testing.T) {
			t.Parallel()
			committed := t.TempDir()
			getenv := env(map[string]string{droppedOutEnv: committed})
			require.ErrorIs(t, selectGenerator(getenv, nil, nil, echo)("target_db", dbCfg, committed), errDroppedOut)
		})

		t.Run("表の DDL を読めなければ、生成しない", func(t *testing.T) {
			t.Parallel()
			getenv := env(map[string]string{droppedOutEnv: t.TempDir()})
			read := func(string) ([]byte, error) { return nil, errRead }
			require.ErrorIs(t, selectGenerator(getenv, nil, nil, read)("target_db", dbCfg, t.TempDir()), errRead)
		})

		t.Run("列を落とす DDL を読めなければ、生成しない", func(t *testing.T) {
			t.Parallel()
			getenv := env(map[string]string{droppedOutEnv: t.TempDir()})
			read := func(name string) ([]byte, error) {
				if name == pgDropColumn {
					return nil, errRead
				}
				return nil, nil
			}
			require.ErrorIs(t, selectGenerator(getenv, nil, nil, read)("target_db", dbCfg, t.TempDir()), errRead)
		})
	})
}

func Test_isSeparate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外にある空のディレクトリを認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isSeparate(t.TempDir(), t.TempDir()))
		})

		t.Run("名前の先頭が同じだけの、隣のディレクトリを認める", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "gen"), 0o750))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "gen-out"), 0o750))
			assert.True(t, isSeparate(filepath.Join(root, "gen"), filepath.Join(root, "gen-out")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ場所と、その下は認めない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			sub := filepath.Join(dir, "pg")
			require.NoError(t, os.Mkdir(sub, 0o750))
			assert.False(t, isSeparate(sub, sub))
			assert.False(t, isSeparate(dir, sub))
		})

		t.Run("中を指す記号リンクは認めない", func(t *testing.T) {
			t.Parallel()
			dir, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(dir, link))
			assert.False(t, isSeparate(dir, link))
		})

		t.Run("大文字と小文字だけが違う名前で中を指しても認めない", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "gen", "sub"), 0o750))
			upper := filepath.Join(root, "GEN", "sub")
			if _, err := os.Stat(upper); err != nil {
				t.Skip("大文字と小文字を区別するファイルシステムでは、別の場所を指す")
			}
			assert.False(t, isSeparate(filepath.Join(root, "gen"), upper))
		})

		t.Run("外にあるディレクトリでも、比べる先が無ければ認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isSeparate(filepath.Join(t.TempDir(), "none"), t.TempDir()))
		})

		t.Run("空でないか、無いディレクトリは認めない", func(t *testing.T) {
			t.Parallel()
			out := t.TempDir()
			assert.False(t, isSeparate(t.TempDir(), filepath.Join(out, "none")))
			require.NoError(t, os.Mkdir(filepath.Join(out, "model"), 0o750))
			assert.False(t, isSeparate(t.TempDir(), out))
		})
	})
}

func Test_realPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記号リンクをたどった先を返す", func(t *testing.T) {
			t.Parallel()
			dir, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(dir, link))
			want, err := realPath(dir)
			require.NoError(t, err)
			got, err := realPath(link)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い場所なら失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := realPath(filepath.Join(t.TempDir(), "none"))
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_withPG(t *testing.T) {
	t.Parallel()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Name = "target_db" }))
	read := func(ddl string, err error) func(string) ([]byte, error) {
		return func(string) ([]byte, error) { return []byte(ddl), err }
	}
	readDDL := read("CREATE TABLE t ()", nil)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コアの表の後に、読んだ DDL の表を pg の下へ生成する", func(t *testing.T) {
			t.Parallel()
			var calls []generateCall
			var gotDDL string
			pg := func(random io.Reader, name string, dbCfg *config.DatabaseConfig, outDir, ddl string) error {
				require.NotNil(t, random)
				gotDDL = ddl
				return recordCalls(&calls, nil)(name, dbCfg, outDir)
			}

			require.NoError(t, withPG(recordCalls(&calls, nil), pg, readDDL)("target_db", dbCfg, "out"))

			assert.Equal(t, []generateCall{
				{name: "target_db", dbName: "target_db", outDir: "out"},
				{name: "target_db", dbName: "target_db", outDir: "out/pg"},
			}, calls)
			assert.Equal(t, "CREATE TABLE t ()", gotDDL)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DDL を読めなければ、何も生成しない", func(t *testing.T) {
			t.Parallel()
			var calls []generateCall
			require.ErrorIs(t, withPG(recordCalls(&calls, nil), nil, read("", errRead))("target_db", dbCfg, "out"), errRead)
			assert.Empty(t, calls)
		})

		t.Run("コアの表の生成に失敗したら、pg を生成せずに返す", func(t *testing.T) {
			t.Parallel()
			var calls []generateCall
			require.ErrorIs(t, withPG(recordCalls(&calls, errGenerate), nil, readDDL)("target_db", dbCfg, "out"), errGenerate)
		})

		t.Run("pg の生成の失敗を返す", func(t *testing.T) {
			t.Parallel()
			var calls []generateCall
			pg := func(io.Reader, string, *config.DatabaseConfig, string, string) error { return errGenerate }
			require.ErrorIs(t, withPG(recordCalls(&calls, nil), pg, readDDL)("target_db", dbCfg, "out"), errGenerate)
		})
	})
}

//nolint:paralleltest // 設定の読み込みがプロセスの環境変数を変える
func Test_generateFromEnv(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	t.Run("正常系", func(t *testing.T) {
		t.Run("指定された DB の設定で、コミットする場所へ 1 回だけ生成する", func(t *testing.T) {
			var calls []generateCall
			require.NoError(t, generateFromEnv(targetEnv("wt1_test"), recordCalls(&calls, nil)))
			assert.Equal(t, []generateCall{{
				name: "wt1_test", dbName: "wt1_test", outDir: "internal/infrastructure/rdb/gormpoc/gen",
			}}, calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("2 つの DB 名が違えば生成しない", func(t *testing.T) {
			var calls []generateCall
			err := generateFromEnv(targetEnv("wt2_test"), recordCalls(&calls, nil))
			require.ErrorIs(t, err, dbguard.ErrTargetMismatch)
			assert.Empty(t, calls)
		})

		t.Run("設定が不正なら生成しない", func(t *testing.T) {
			t.Setenv("DB_PORT", "not-a-port")
			var calls []generateCall
			err := generateFromEnv(targetEnv("wt1_test"), recordCalls(&calls, nil))
			require.ErrorIs(t, err, errConfig)
			assert.Empty(t, calls)
		})

		t.Run("生成の失敗を返す", func(t *testing.T) {
			var calls []generateCall
			err := generateFromEnv(targetEnv("wt1_test"), recordCalls(&calls, errGenerate))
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

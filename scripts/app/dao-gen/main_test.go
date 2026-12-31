package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	oldFile  = "app/model/old.gen.go"
	newFile  = "app/model/new.gen.go"
	newModel = "package model\ntype Row struct{}\n"
)

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func newOutDir(t *testing.T) string {
	t.Helper()
	outDir := newModuleOutDir(t)
	put(t, outDir, oldFile, "old")
	return outDir
}

func newModuleOutDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	put(t, root, "go.mod", "module example.com/dao-test\n")
	return filepath.Join(root, "dao", "gen")
}

// files は、出力先の親の下にあるファイルを返します。出力先のほかに何かが残っていれば、空のディレクトリでも失敗にします。
func files(t *testing.T, outDir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	root := filepath.Dir(outDir)
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // path は t.TempDir 配下
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		got[name] = string(content)
		return err
	}))
	return got
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定の DB から生成して出力先を入れ替え、0 を返す", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			var name string
			outDir := newOutDir(t)

			code := run(
				&stderr,
				outDir,
				func() (config.Config, error) { return config.MockConfigForTest(t), nil },
				func(dbCfg config.DatabaseConfig, dir string) error {
					name = dbCfg.DBName()
					put(t, dir, newFile, newModel)
					return nil
				},
			)

			assert.Equal(t, 0, code)
			assert.Equal(t, config.NewDatabaseConfig(config.MockConfigForTest(t)).DBName(), name)
			assert.Equal(t, map[string]string{"gen/" + newFile: newModel}, files(t, outDir))
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定を読めなければ、原因を出さずに 1 を返し、生成しない", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			called := false

			code := run(&stderr, newOutDir(t),
				func() (config.Config, error) { return config.Config{}, xerrors.New("password=leaked") },
				func(config.DatabaseConfig, string) error { called = true; return nil })

			assert.Equal(t, 1, code)
			assert.False(t, called)
			assert.Equal(t, errConfig.Error()+"\n", stderr.String())
		})

		t.Run("生成に失敗したら、理由を書いて 1 を返す", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer

			code := run(&stderr, newOutDir(t), func() (config.Config, error) { return config.MockConfigForTest(t), nil },
				func(config.DatabaseConfig, string) error { return xerrors.New("generate failed") })

			assert.Equal(t, 1, code)
			assert.Equal(t, "generate failed\n", stderr.String())
		})
	})
}

func Test_rebuild(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一時出力の import でビルドし、入れ替え時に本来の import に直す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			const queryFile = "app/query/query.gen.go"
			const queryPrefix = "package query\nimport \"example.com/dao-test/dao/"
			const querySuffix = "gen/app/model\"\nvar _ model.Row\n"
			require.NoError(t, rebuild(outDir, func(dir string) error {
				put(t, dir, newFile, newModel)
				put(t, dir, queryFile, queryPrefix+filepath.Base(filepath.Dir(dir))+"/"+querySuffix)
				return nil
			}))
			assert.Equal(t, map[string]string{
				"gen/" + newFile:   newModel,
				"gen/" + queryFile: queryPrefix + querySuffix,
			}, files(t, outDir))
		})

		t.Run("出力先が無くても作る", func(t *testing.T) {
			t.Parallel()
			outDir := newModuleOutDir(t)
			require.NoError(t, rebuild(outDir, func(dir string) error { put(t, dir, newFile, newModel); return nil }))
			assert.Equal(t, map[string]string{"gen/" + newFile: newModel}, files(t, outDir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		before := map[string]string{"gen/" + oldFile: "old"}

		t.Run("生成物がコンパイルできなければ、理由を返して前の生成物をそのまま残す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			err := rebuild(outDir, func(dir string) error {
				put(t, dir, "app/query/items.gen.go", `package query
type items struct{ Table int }
func (q items) Table() {}
`)
				return nil
			})
			require.ErrorIs(t, err, errBuild)
			require.ErrorContains(t, err, "field and method with the same name Table")
			assert.Equal(t, before, files(t, outDir))
		})

		t.Run("書きかけで失敗したら、前の生成物をそのまま残す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			errGenerate := xerrors.New("generate failed")
			require.ErrorIs(t, rebuild(outDir, func(dir string) error {
				put(t, dir, newFile, "partial")
				return errGenerate
			}), errGenerate)
			assert.Equal(t, before, files(t, outDir))
		})

		t.Run("書きかけで panic しても、前の生成物をそのまま残す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			assert.Panics(t, func() {
				_ = rebuild(outDir, func(dir string) error {
					put(t, dir, newFile, "partial")
					panic("disk full")
				})
			})
			assert.Equal(t, before, files(t, outDir))
		})

		t.Run("何も生成しなければ失敗し、前の生成物をそのまま残す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			require.ErrorIs(t, rebuild(outDir, func(string) error { return nil }), errBuild)
			assert.Equal(t, before, files(t, outDir))
		})

		t.Run("生成先を作るだけなら失敗し、前の生成物をそのまま残す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			require.ErrorIs(t, rebuild(outDir, func(dir string) error { return os.MkdirAll(dir, 0o750) }), errEmptyOutput)
			assert.Equal(t, before, files(t, outDir))
		})

		t.Run("出力先の親を作れなければ失敗する", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "file", "")
			require.ErrorContains(t, rebuild(filepath.Join(root, "file", "gen"), nil), "failed to create the output parent")
		})
	})
}

func Test_moveImports(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作業ディレクトリの名前だけを除く", func(t *testing.T) {
			t.Parallel()
			outDir := filepath.Join(t.TempDir(), "gen")
			put(t, outDir, newFile, "m/tmp-1/gen m/tmp-12/gen")
			require.NoError(t, moveImports(outDir, "tmp-1"))
			assert.Equal(t, map[string]string{"gen/" + newFile: "m/gen m/tmp-12/gen"}, files(t, outDir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, moveImports(filepath.Join(t.TempDir(), "none"), "tmp-1"), "failed to open the generated files")
		})

		t.Run("生成ファイル以外しか無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			outDir := t.TempDir()
			put(t, outDir, "app/model/model.go", newModel)
			require.ErrorIs(t, moveImports(outDir, "tmp-1"), errEmptyOutput)
		})
	})
}

func Test_swap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しいものを置き、前のものを消す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			next := outDir + "-next"
			put(t, next, newFile, "new")
			require.NoError(t, swap(outDir, next, outDir+"-old"))
			assert.Equal(t, map[string]string{"gen/" + newFile: "new"}, files(t, outDir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しいものを置けなければ、前のものを戻す", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			require.ErrorContains(t, swap(outDir, outDir+"-none", outDir+"-old"), "failed to put the new output")
			assert.Equal(t, map[string]string{"gen/" + oldFile: "old"}, files(t, outDir))
		})

		t.Run("前のものを退避できなければ、入れ替えない", func(t *testing.T) {
			t.Parallel()
			outDir := newOutDir(t)
			next := outDir + "-next"
			put(t, next, newFile, "new")
			require.ErrorContains(t, swap(outDir, next, filepath.Join(outDir, "inside")), "failed to move the previous output")
			assert.FileExists(t, filepath.Join(outDir, oldFile))
		})
	})
}

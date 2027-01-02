package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markers"
	"go-boilerplate/scripts/setup/lib/markertree"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sharedFile    = "scripts/setup/lib/files/files.go"
	otherToolFile = "scripts/setup/other-tool/main.go"
)

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // テスト内で組み立てたパス
	require.NoError(t, err)

	return string(content)
}

// 印をそのまま書くと、ほかの撤去の道具と行数の照合が、このファイルの行を本物として扱う。
func enclosed(name, body string) string {
	return "<!-- " + name + ":begin -->\n" + body + "<!-- " + name + ":end -->\n"
}

func newTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, "README.md", "# api\n"+enclosed(marker, "これは雛形です。\n")+"本文\n")
	write(t, root, "docs/plan/a.md", "計画\n")
	write(t, root, "scripts/lint/marker-baseline/baseline.json", "{}\n")
	write(t, root, ".github/workflows/setup-scripts-check.yaml", "name: Setup\n")
	write(t, root, ".github/egress.toml",
		"[job.\"setup-scripts-check.yaml:a\"]\nclasses = []\n\n[job.\"other.yaml:a\"]\nclasses = []\n")
	write(t, root, selfDir+"/main.go", "package main\n")

	return root
}

func repository(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

func scanned(t *testing.T, root string) []string {
	t.Helper()

	found, err := files.List(root, func(rel string) bool {
		return slices.Contains([]string{".git", "node_modules", "vendor"}, filepath.Base(rel))
	}, isScanTarget)
	require.NoError(t, err)

	return found
}

func importsShared(t *testing.T, root, rel string) bool {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), rel, read(t, root, rel), parser.ImportsOnly)
	require.NoError(t, err)

	return slices.ContainsFunc(file.Imports, func(spec *ast.ImportSpec) bool {
		imported, err := strconv.Unquote(spec.Path.Value)
		require.NoError(t, err)

		return strings.Contains(imported, "/scripts/setup/lib/")
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の区間、丸ごと消すもの、宣言、自分を消し、結果を出す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			var stdout bytes.Buffer

			require.NoError(t, run(root, nil, &stdout, io.Discard))
			assert.Equal(t, "# api\n本文\n", read(t, root, "README.md"))
			assert.NoDirExists(t, filepath.Join(root, selfDir))
			assert.Contains(t, stdout.String(), "このツールも撤去しました")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(newTree(t), []string{"extra"}, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(newTree(t), []string{"--dry-run"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_remove(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消したものを全部、結果に書く", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			report, err := remove(root, false)
			require.NoError(t, err)
			assert.NoDirExists(t, filepath.Join(root, "docs/plan"))
			assert.NoDirExists(t, filepath.Join(root, "scripts/lint/marker-baseline"))
			assert.NoFileExists(t, filepath.Join(root, ".github/workflows/setup-scripts-check.yaml"))
			assert.NotContains(t, read(t, root, ".github/egress.toml"), "setup-scripts-check")
			assert.Contains(t, read(t, root, ".github/egress.toml"), "other.yaml")
			assert.Contains(t, report, "除去完了: 1 件\n  - README.md (3 行)\n")
			assert.Contains(t, report, "削除完了: 3 件\n")
			assert.Contains(t, report, "宣言の除去完了: 1 件\n  - .github/egress.toml\n")
		})

		t.Run("dry-run では、同じ対象を挙げて、何も変えない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := read(t, root, "README.md")

			report, err := remove(root, true)
			require.NoError(t, err)
			assert.Contains(t, report, "【Dry Run】除去対象: 1 件\n  - README.md (3 行)\n")
			assert.Contains(t, report, "【Dry Run】削除対象: 3 件\n")
			assert.Contains(t, report, "【Dry Run】宣言の除去対象: 1 件\n")
			assert.Equal(t, before, read(t, root, "README.md"))
			assert.DirExists(t, filepath.Join(root, "docs/plan"))
			assert.DirExists(t, filepath.Join(root, selfDir))
			assert.Contains(t, read(t, root, ".github/egress.toml"), "setup-scripts-check")
		})

		t.Run("落とすものが無ければ、自分を残す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, selfDir+"/main.go", "package main\n")

			report, err := remove(root, false)
			require.NoError(t, err)
			assert.Equal(t, "除去対象は見つかりませんでした。\n", report)
			assert.DirExists(t, filepath.Join(root, selfDir))
		})

		t.Run("ほかの道具が残っていれば、共有の部品を消さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, sharedFile, "package files\n")
			write(t, root, otherToolFile, "package main\n")

			report, err := remove(root, false)
			require.NoError(t, err)
			assert.NoDirExists(t, filepath.Join(root, selfDir))
			assert.FileExists(t, filepath.Join(root, sharedFile))
			assert.NotContains(t, report, "scripts/setup/lib")
		})

		t.Run("ほかの道具が先に消えていれば、共有の部品も消して、結果に書く", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "scripts/setup/README.md", "説明\n")
			write(t, root, sharedFile, "package files\n")
			write(t, root, otherToolFile, "package main\n")
			require.NoError(t, os.RemoveAll(filepath.Join(root, "scripts/setup/other-tool")))

			report, err := remove(root, false)
			require.NoError(t, err)
			assert.NoDirExists(t, filepath.Join(root, selfDir))
			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/lib"))
			assert.FileExists(t, filepath.Join(root, "scripts/setup/README.md"))
			assert.Contains(t, report, "削除完了: 4 件\n")
			assert.Contains(t, report, "  - scripts/setup/lib\n")
		})

		t.Run("dry-run では、共有の部品を消す物に挙げて、消さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, sharedFile, "package files\n")

			report, err := remove(root, true)
			require.NoError(t, err)
			assert.Contains(t, report, "【Dry Run】削除対象: 4 件\n")
			assert.Contains(t, report, "  - scripts/setup/lib\n")
			assert.FileExists(t, filepath.Join(root, sharedFile))
			assert.DirExists(t, filepath.Join(root, selfDir))
		})

		t.Run("上流だけの文書と検査を、丸ごと消すものに挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Subset(t, deletedPaths, []string{
				"docs/get-started/boilerplate-only-conventions.md",
				"docs/get-started/boilerplate-only-conventions.ja.md", // doc-pair:line
				"docs/plan",
				"scripts/lint/premise-lint",
				"scripts/lint/marker-baseline",
			})
		})

		t.Run("消す workflow がもう無ければ、宣言も残っていない", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			const workflow = ".github/workflows/setup-scripts-check.yaml"

			assert.Contains(t, deletedPaths, workflow)

			_, err := os.Stat(filepath.Join(root, workflow))
			exists := err == nil

			assert.Equal(t, exists, strings.Contains(read(t, root, ".github/egress.toml"), `[job."setup-scripts-check.yaml:`))
			assert.Equal(t, exists, strings.Contains(read(t, root, ".github/settings/checks.json"), `"workflow": "setup-scripts-check.yaml"`))
		})

		t.Run("丸ごと消すものが、このリポジトリに全部ある", func(t *testing.T) {
			t.Parallel()

			root := repository(t)

			for _, rel := range deletedPaths {
				// verify-setup が先に走ると、この 1 つだけが無くなる。
				if rel == ".github/workflows/setup-scripts-check.yaml" {
					continue
				}

				_, err := os.Stat(filepath.Join(root, rel))
				require.NoError(t, err, rel)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の対応が崩れていれば、何も消す前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := read(t, root, "README.md")
			write(t, root, "z.md", "<!-- "+marker+":end -->\n")

			_, err := remove(root, false)
			require.ErrorIs(t, err, markers.ErrBlockNotBegun)
			assert.Equal(t, before, read(t, root, "README.md"))
			assert.DirExists(t, filepath.Join(root, "docs/plan"))
			assert.DirExists(t, filepath.Join(root, selfDir))
		})

		t.Run("道具の置き場を読めなければ、何も書く前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := read(t, root, "README.md")
			require.NoError(t, os.RemoveAll(filepath.Join(root, setupDir)))

			_, err := remove(root, false)
			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.Equal(t, before, read(t, root, "README.md"))
			assert.DirExists(t, filepath.Join(root, "docs/plan"))
		})

		t.Run("検査の正本が壊れていれば、何も書く前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			before := read(t, root, "README.md")
			write(t, root, ".github/settings/checks.json", "{")

			_, err := remove(root, false)
			require.ErrorContains(t, err, "checks.json")
			assert.Equal(t, before, read(t, root, "README.md"))
			assert.DirExists(t, filepath.Join(root, "docs/plan"))
			assert.DirExists(t, filepath.Join(root, selfDir))
		})
	})
}

func Test_unusedSharedPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの道具が残っていれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, sharedFile, "")
			write(t, root, otherToolFile, "")

			got, err := unusedSharedPaths(root)
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("残るのがこの道具とファイルだけなら、共有の部品を返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, sharedFile, "")
			write(t, root, "scripts/setup/README.md", "")

			got, err := unusedSharedPaths(root)
			require.NoError(t, err)
			assert.Equal(t, []string{"scripts/setup/lib"}, got)
		})

		t.Run("共有の部品がもう無ければ、何も返さない", func(t *testing.T) {
			t.Parallel()

			got, err := unusedSharedPaths(newTree(t))
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("初期設定の道具の外で共有の部品を使うものは、この道具が全部消す", func(t *testing.T) {
			t.Parallel()

			root := repository(t)

			require.True(t, importsShared(t, root, selfDir+"/main.go"))

			for _, rel := range scanned(t, root) {
				inTool := strings.HasPrefix(path.Dir(rel), setupDir+"/")
				if strings.HasSuffix(rel, ".go") && !inTool {
					assert.False(t, importsShared(t, root, rel), rel)
				}
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("道具の置き場を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := unusedSharedPaths(t.TempDir())
			require.ErrorIs(t, err, fs.ErrNotExist)
			require.ErrorContains(t, err, "scripts/setup を読めません")
		})
	})
}

func Test_apply(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下見と実行で、同じ対象を返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			planned, err := apply(root, true)
			require.NoError(t, err)

			done, err := apply(root, false)
			require.NoError(t, err)
			assert.Equal(t, planned, done)
			assert.Equal(t, []string{".github/egress.toml"}, done.undeclared)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := apply(filepath.Join(t.TempDir(), "absent"), true)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_stripFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印のあるファイルだけを、消した行数と一緒に返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "vendor/a.md", enclosed(marker, ""))
			write(t, root, "node_modules/a.md", enclosed(marker, ""))
			write(t, root, ".git/a.md", enclosed(marker, ""))
			write(t, root, "internal/a.md", enclosed("sample-api", ""))

			got, err := stripFiles(root, false)
			require.NoError(t, err)
			assert.Equal(t, []markertree.File{{Path: "README.md", Removed: 3}}, got)
			assert.Equal(t, enclosed(marker, ""), read(t, root, "vendor/a.md"))
			assert.Equal(t, enclosed(marker, ""), read(t, root, "node_modules/a.md"))
			assert.Equal(t, enclosed(marker, ""), read(t, root, ".git/a.md"))
			assert.Equal(t, enclosed("sample-api", ""), read(t, root, "internal/a.md"))
		})

		t.Run("このリポジトリの走査の対象は、全部の印の対応が取れ、印が 1 つはある", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			found := 0

			for _, rel := range scanned(t, root) {
				result, err := markers.Strip(read(t, root, rel), marker)
				require.NoError(t, err, rel)

				found += result.Removed
			}

			assert.Positive(t, found)
		})

		t.Run("名前を縮めた印が、このリポジトリに無い", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			shortened := regexp.MustCompile(`(?://|#|<!--)\s*boilerplate:(?:begin|end|line|replace-)`)

			for _, rel := range scanned(t, root) {
				content := read(t, root, rel)
				if strings.Contains(content, "boilerplate:") {
					assert.NotRegexp(t, shortened, content, rel)
				}
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := stripFiles(filepath.Join(t.TempDir(), "absent"), true)
			require.Error(t, err)
		})
	})
}

func Test_isScanTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拡張子や名前で絞らない", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{"README.md", "makefile", "docs/adr/README.md", "docs/portal/manifest.yaml", "docs/coverage-policy.md"} {
				assert.True(t, isScanTarget(rel), rel)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物、丸ごと消すもの、自分を外す", func(t *testing.T) {
			t.Parallel()

			for _, excluded := range append(append([]string{selfDir}, excludedPaths...), deletedPaths...) {
				assert.False(t, isScanTarget(excluded), excluded)
				assert.False(t, isScanTarget(excluded+"/a.go"), excluded)
			}
		})
	})
}

func Test_describe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象が無くても、件数を 0 と書く", func(t *testing.T) {
			t.Parallel()

			got := describe(removal{}, false)
			assert.Contains(t, got, "\n除去完了: 0 件\n\n削除完了: 0 件\n\n宣言の除去完了: 0 件\n")
		})

		t.Run("dry-run では、次の手順を書く", func(t *testing.T) {
			t.Parallel()

			got := describe(removal{
				stripped: []markertree.File{{Path: "a.md", Removed: 2}}, deleted: []string{"b"}, undeclared: []string{"c"},
			}, true)
			assert.Contains(t, got, "モード: dry-run")
			assert.Contains(t, got, "  - a.md (2 行)\n")
			assert.Contains(t, got, "  - b\n")
			assert.Contains(t, got, "  - c\n")
			assert.Contains(t, got, "次の手順: DRY_RUN を外して再実行")
		})
	})
}

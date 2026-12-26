package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	return root
}

func soundTree() map[string]string {
	return map[string]string{
		"docs/adr/" + knownNumber + "-" + knownSlug + ".md": "# " + knownADR + ": 題\n",
		"docs/spec/doc.md": "",
		"docs/rules.md":    knownADR + " (" + knownSlug + ")\n",
		"docs/rules.ja.md": "", // doc-pair:line
		docRoutesFile:      "x/* = docs/rules.md\n",
	}
}

func Test_findingsError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 件を 1 行にして、検査の名前を添える", func(t *testing.T) {
			t.Parallel()

			err := findingsError{{"a.md", "1"}, {"b.md", "2"}}
			assert.Equal(t, "✘ doc-ref-lint: a.md: 1\n✘ doc-ref-lint: b.md: 2", err.Error())
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指摘が無ければ成功し、ファイルを変えない", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["docs/rules.md"] = knownADR
			root := writeTree(t, tree)
			require.NoError(t, run(nil, root, io.Discard))
			content, err := os.ReadFile(filepath.Join(root, "docs/rules.md")) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, knownADR, string(content))
		})

		t.Run("使い方の表示を失敗にしない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-h"}, t.TempDir(), io.Discard))
		})

		t.Run("-write で、番号だけの参照を書き戻して成功する", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["docs/rules.md"] = knownADR + " を見る\n"
			root := writeTree(t, tree)
			require.NoError(t, run([]string{"-write"}, root, io.Discard))
			content, err := os.ReadFile(filepath.Join(root, "docs/rules.md")) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, knownADR+" ("+knownSlug+") を見る\n", string(content))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("-write でも、リンクをたどって AGENTS.md を変えない", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["AGENTS.md"] = knownADR + "\n"
			root := writeTree(t, tree)
			link := filepath.Join(root, "CLAUDE.md")
			require.NoError(t, os.Symlink("AGENTS.md", link))

			var checked, written bytes.Buffer
			require.NoError(t, run(nil, root, &checked))
			assert.Empty(t, checked.String())
			require.NoError(t, run([]string{"-write"}, root, &written))
			assert.Equal(t, "doc-ref-lint: \""+link+"\" は書き戻しません（リンクと AGENTS.md は対象外）\n", written.String())
			content, err := os.ReadFile(filepath.Join(root, "AGENTS.md")) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, knownADR+"\n", string(content))
		})

		t.Run("-write でも、入れ子の AGENTS.md を変えず、飛ばしたことを知らせる", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["scripts/AGENTS.md"] = knownADR + "\n"
			root := writeTree(t, tree)
			path := filepath.Join(root, "scripts/AGENTS.md")

			var stdout bytes.Buffer
			require.NoError(t, run([]string{"-write"}, root, &stdout))
			assert.Equal(t, "doc-ref-lint: \""+path+"\" は書き戻しません（リンクと AGENTS.md は対象外）\n", stdout.String())
			content, err := os.ReadFile(path) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, knownADR+"\n", string(content))
		})

		t.Run("入れ子の AGENTS.md の指摘も返す", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["scripts/AGENTS.md"] = unknownADR
			var findings findingsError
			require.ErrorAs(t, run(nil, writeTree(t, tree), io.Discard), &findings)
			require.Len(t, findings, 1)
			assert.Contains(t, findings[0].String(), "scripts/AGENTS.md")
		})

		t.Run("指摘があれば、それを返す", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["docs/rules.md"] = unknownADR
			var findings findingsError
			require.ErrorAs(t, run(nil, writeTree(t, tree), io.Discard), &findings)
			assert.Equal(t, findingsError{{"docs/rules.md", unknownADR + " does not exist"}}, findings)
		})

		t.Run("知らないフラグで失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, run([]string{"-unknown"}, t.TempDir(), io.Discard), "failed to parse flags")
		})

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(nil, filepath.Join(t.TempDir(), "none"), io.Discard), fs.ErrNotExist)
		})

		t.Run("調べる対象が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(nil, t.TempDir(), io.Discard), errNoTargets)
		})
	})
}

func Test_listFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得物と作業用の置き場、入れ子の worktree を除いて、相対パスで返す", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{
				"a.md": "", "b/c.go": "", "b/node_modules/x.js": "", "vendor/x.go": "", "tmp/x.md": "",
				".git/x": "", ".claude/worktrees/x/.git": "", ".claude/worktrees/x/AGENTS.md": "", "docs/worktrees/a.md": "",
				"clone/.git/HEAD": "", "clone/a.md": "",
			})
			files, err := listFiles(root)
			require.NoError(t, err)
			assert.Equal(t, []string{"a.md", "b/c.go", "docs/worktrees/a.md"}, files)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := listFiles(filepath.Join(t.TempDir(), "none"))
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_isNestedCheckout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		tree := fstest.MapFS{".git/HEAD": {}, "docs/a.md": {}, "wt/.git": {}, "clone/.git/HEAD": {}}

		t.Run(".git のファイルがある worktree を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isNestedCheckout(tree, "wt"))
		})

		t.Run(".git のフォルダがある clone を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isNestedCheckout(tree, "clone"))
		})

		t.Run("調べる木の根は、.git があっても除かない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isNestedCheckout(tree, "."))
		})

		t.Run(".git の無いフォルダは除かない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isNestedCheckout(tree, "docs"))
		})
	})
}

func Test_inspect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("補える参照を、書き戻しを頼まれなければファイルに触れずに通す", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["docs/rules.md"] = knownADR
			root := writeTree(t, tree)
			files, err := listFiles(root)
			require.NoError(t, err)
			findings, err := inspect(root, files, false, io.Discard)
			require.NoError(t, err)
			assert.Empty(t, findings)
			content, err := os.ReadFile(filepath.Join(root, "docs/rules.md")) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, knownADR, string(content))
		})

		t.Run("ADR の置き場にある、ADR でないファイルを読まない", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, soundTree())
			files, err := listFiles(root)
			require.NoError(t, err)
			findings, err := inspect(root, append(files, "docs/"+adrDir+"notes.txt", "docs/"+adrDir+"none.md"), false, io.Discard)
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照・題・経路の指摘を集める", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{
				"a.md":                         unknownADR + " " + adrDir + "9999-x.md\n- kind: adr\n",
				"docs/" + adrDir + "0001-a.md": "# 題\n",
				docRoutesFile:                  "x/* = docs/gone.md\n",
				"docs/spec/ignore.md":          "",
			})
			files, err := listFiles(root)
			require.NoError(t, err)
			findings, err := inspect(root, files, false, io.Discard)
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{"a.md", unknownADR + " does not exist"},
				{"a.md", unknownADR + " does not exist (referenced as " + adrDir + "9999-x.md)"},
				{"a.md", "L2: kind: adr entry must carry both id and slug"},
				{"docs/" + adrDir + "0001-a.md", "ADR filename and H1 disagree"},
				{docRoutesFile, "L1: routes to docs/gone.md, which does not exist"},
			}, findings)
		})

		// doc-pair:begin
		t.Run("訳の指摘も集める", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{"docs/a.md": "", "docs/spec/doc.md": ""})
			findings, err := inspect(root, []string{"docs/a.md", "docs/spec/doc.md"}, false, io.Discard)
			require.NoError(t, err)
			assert.Equal(t, []finding{{"docs/a.md", "missing docs/a.ja.md"}}, findings)
		})
		// doc-pair:end

		t.Run("読めないファイルがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspect(t.TempDir(), []string{"none.md"}, false, io.Discard)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("ADR だけの木でも、題の食い違いを返す", func(t *testing.T) {
			t.Parallel()

			file := "docs/" + adrDir + "0001-a.md"
			findings, err := inspect(writeTree(t, map[string]string{file: "# 題\n"}), []string{file}, false, io.Discard)
			require.NoError(t, err)
			assert.Contains(t, findings, finding{file, "ADR filename and H1 disagree"})
		})

		t.Run("経路表だけの木でも、経路の指摘を返す", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{docRoutesFile: "x/* = docs/gone.md\n"})
			findings, err := inspect(root, []string{docRoutesFile}, false, io.Discard)
			require.NoError(t, err)
			assert.Contains(t, findings, finding{docRoutesFile, "L1: routes to docs/gone.md, which does not exist"})
		})

		t.Run("対象でないファイルだけなら、調べる対象が無いとして失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspect(t.TempDir(), []string{"docs/" + adrDir + "notes.txt", "LICENSE"}, false, io.Discard)
			require.ErrorIs(t, err, errNoTargets)
		})

		t.Run("後のファイルを読めなければ、先のファイルも書き戻さない", func(t *testing.T) {
			t.Parallel()

			tree := soundTree()
			tree["a.md"] = knownADR
			root := writeTree(t, tree)
			files, err := listFiles(root)
			require.NoError(t, err)
			_, err = inspect(root, append(files, "none.md"), true, io.Discard)
			require.ErrorIs(t, err, fs.ErrNotExist)
			content, err := os.ReadFile(filepath.Join(root, "a.md")) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, knownADR, string(content))
		})
	})
}

func Test_applyRewrites(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルは書き戻し、リンクは飛ばして名前を 1 行で知らせる", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{"a.md": "old", "AGENTS.md": "old"})
			file, link := filepath.Join(root, "a.md"), filepath.Join(root, "CLAUDE.md")
			require.NoError(t, os.Symlink("AGENTS.md", link))

			var stdout bytes.Buffer
			require.NoError(t, applyRewrites([]rewrite{{link, "new"}, {file, "new"}}, &stdout))
			assert.Equal(t, "doc-ref-lint: \""+link+"\" は書き戻しません（リンクと AGENTS.md は対象外）\n", stdout.String())
			content, err := os.ReadFile(file) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, "new", string(content))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き戻せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			missing := filepath.Join(t.TempDir(), "none")
			require.ErrorIs(t, applyRewrites([]rewrite{{missing, "new"}}, io.Discard), fs.ErrNotExist)
		})

		t.Run("知らせを書けなければ、書き戻しは済ませてから失敗する", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{"a.md": "old"})
			file, link := filepath.Join(root, "a.md"), filepath.Join(root, "CLAUDE.md")
			require.NoError(t, os.Symlink("AGENTS.md", link))

			reader, writer := io.Pipe()
			require.NoError(t, reader.Close())
			require.ErrorIs(t, applyRewrites([]rewrite{{link, "new"}, {file, "new"}}, writer), io.ErrClosedPipe)
			content, err := os.ReadFile(file) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, "new", string(content))
		})
	})
}

func Test_overwrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権限を保って中身を替える", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "a.sh")
			require.NoError(t, os.WriteFile(path, []byte("old"), 0o700)) //nolint:gosec // 実行権限が書き戻しの後も残ることを見る
			written, err := overwrite(path, "new")
			require.NoError(t, err)
			assert.True(t, written)
			content, err := os.ReadFile(path) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, "new", string(content))
			assert.Equal(t, fs.FileMode(0o700), info.Mode().Perm())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクなら、先のファイルもリンクも変えない", func(t *testing.T) {
			t.Parallel()

			root := writeTree(t, map[string]string{"a.md": "old"})
			link := filepath.Join(root, "link.md")
			require.NoError(t, os.Symlink("a.md", link))
			written, err := overwrite(link, "new")
			require.NoError(t, err)
			assert.False(t, written)
			target, err := os.Readlink(link)
			require.NoError(t, err)
			assert.Equal(t, "a.md", target)
			content, err := os.ReadFile(filepath.Join(root, "a.md")) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, "old", string(content))
		})

		t.Run("無いファイルを作らない", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "none")
			_, err := overwrite(path, "x")
			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.NoFileExists(t, path)
		})

		t.Run("書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := overwrite(t.TempDir(), "x")
			require.ErrorContains(t, err, "failed to write file")
		})
	})
}

func Test_toSet(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した名前だけを含む", func(t *testing.T) {
			t.Parallel()

			set := toSet([]string{"a"})
			assert.True(t, set["a"])
			assert.False(t, set["b"])
		})
	})
}

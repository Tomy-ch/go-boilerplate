package main

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// staleGuide は、前の生成が残した文書。出力ディレクトリに触れたかを見るために置く。
const staleGuide = guidesRoot + "/stale.md"

// newGuidesTool は、manifest と、複製元の a.md、前の生成の残りを置いた tool を返す。
func newGuidesTool(t *testing.T, body string) tool {
	t.Helper()

	return newTool(t, map[string]string{manifestFile: body, "a.md": "# A\n", staleGuide: "old\n"}, nil)
}

// linkOutside は、リポジトリの外のファイルを指すシンボリックリンクを name に置く。
func linkOutside(t *testing.T, tl tool, name string) {
	t.Helper()

	secret := filepath.Join(t.TempDir(), "secret.md")
	require.NoError(t, os.WriteFile(secret, []byte("secret\n"), 0o600))
	require.NoError(t, os.Symlink(secret, tl.path(name)))
}

// assertUntouched は、前の生成の残りがそのままで、新しい文書が増えていないことを確かめる。
func assertUntouched(t *testing.T, tl tool) {
	t.Helper()

	entries, err := os.ReadDir(tl.path(guidesRoot))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "old\n", contentOf(t, tl, staleGuide))
}

func Test_tool_generateGuides(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の生成の残りを消してから複製し、件数を報告する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			var out bytes.Buffer
			tl.stdout = &out

			require.NoError(t, tl.generateGuides())
			assert.Equal(t, "# A\n", contentOf(t, tl, "docs/portal/guides/a.md"))
			assert.NoFileExists(t, tl.path(staleGuide))
			assert.Contains(t, out.String(), "✔ [adr] a.md -> docs/portal/guides/a.md\n")
			assert.Contains(t, out.String(), "✅ 1 件を docs/portal/guides へ複製しました\n")
		})

		t.Run("PORTAL_DOCS_DIR があれば、その下へ複製する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.getenv = func(string) string { return "out" }

			require.NoError(t, tl.generateGuides())
			assert.Equal(t, "# A\n", contentOf(t, tl, "out/portal/guides/a.md"))
			assert.FileExists(t, tl.path(staleGuide))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複製できない対があれば、出力に触れる前に失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: missing.md, dst: docs/portal/guides/a.md}]\n")

			require.ErrorIs(t, tl.generateGuides(), errMissingSources)
			assertUntouched(t, tl)
		})

		t.Run("始まりを報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.stdout = &limitedWriter{}

			require.ErrorIs(t, tl.generateGuides(), errWrite)
		})

		t.Run("出力ディレクトリを消せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に関わらず消せるため、消せないディレクトリを作れない")
			}
			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			require.NoError(t, os.Chmod(tl.path(guidesRoot), 0o500))       //nolint:gosec // G302: 書き込めないディレクトリを作る
			t.Cleanup(func() { _ = os.Chmod(tl.path(guidesRoot), 0o700) }) //nolint:gosec // G302: 後片付けのため、消せる権限へ戻す

			err := tl.generateGuides()

			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, "remove ")
		})

		t.Run("複製元が出力ディレクトリの中なら、出力に触れる前に失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: "+staleGuide+", dst: docs/portal/guides/a.md}]\n")

			require.ErrorIs(t, tl.generateGuides(), errSourceInsideOutput)
			assertUntouched(t, tl)
		})

		t.Run("消した後の報告ができなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.stdout = &limitedWriter{left: 1}

			require.ErrorIs(t, tl.generateGuides(), errWrite)
		})

		t.Run("複製の途中で書けなくなれば失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}, {src: a.md, dst: docs/portal/guides/b.md}]\n")
			tl.stdout = &limitedWriter{left: 3}

			require.ErrorIs(t, tl.generateGuides(), errWrite)
			assert.FileExists(t, tl.path("docs/portal/guides/b.md"))
		})

		t.Run("複製元がフォルダなら、出力に触れる前に失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: docs, dst: docs/portal/guides/a.md}]\n")

			require.ErrorIs(t, tl.generateGuides(), errMissingSources)
			assertUntouched(t, tl)
		})

		t.Run("複製元がリポジトリの外を指すリンクなら、出力に触れる前に失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: linked.md, dst: docs/portal/guides/a.md}]\n")
			linkOutside(t, tl, "linked.md")

			require.ErrorContains(t, tl.generateGuides(), "stat linked.md")
			assertUntouched(t, tl)
		})

		t.Run("複製先が出力ディレクトリそのものなら、出力に触れる前に失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides}]\n")

			require.ErrorIs(t, tl.generateGuides(), errOutsideOutput)
			assertUntouched(t, tl)
		})

		t.Run("複製先がほかの文書の下なら、出力に触れる前に失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}, {src: a.md, dst: docs/portal/guides/a.md/b.md}]\n")

			require.ErrorIs(t, tl.generateGuides(), errNestedDestination)
			assertUntouched(t, tl)
		})

		t.Run("完了を報告できなければ、複製した後でも失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.stdout = &limitedWriter{left: 3}

			require.ErrorIs(t, tl.generateGuides(), errWrite)
			assert.Equal(t, "# A\n", contentOf(t, tl, "docs/portal/guides/a.md"))
		})
	})
}

func Test_tool_loadCopyEntries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複製できると確かめた対を返す", func(t *testing.T) {
			t.Parallel()

			entries, err := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n").loadCopyEntries()

			require.NoError(t, err)
			assert.Equal(t, []copyEntry{{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"}}, entries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("manifest が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).loadCopyEntries()

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("manifest を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGuidesTool(t, "[a]\n").loadCopyEntries()

			require.ErrorIs(t, err, errManifestShape)
		})

		t.Run("section が配列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGuidesTool(t, "adr: {src: a.md}\n").loadCopyEntries()

			require.ErrorIs(t, err, errSectionNotListed)
		})

		t.Run("複製する文書が 0 件なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGuidesTool(t, "meta: {}\nadr: []\n").loadCopyEntries()

			require.ErrorIs(t, err, errNoEntries)
		})

		t.Run("複製先が出力ディレクトリの外なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGuidesTool(t, "adr: [{src: a.md, dst: docs/a.md}]\n").loadCopyEntries()

			require.ErrorIs(t, err, errOutsideOutput)
		})

		t.Run("複製元の有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGuidesTool(t, "adr: [{src: a.md/b.md, dst: docs/portal/guides/a.md}]\n").loadCopyEntries()

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "stat a.md/b.md")
		})

		t.Run("複製元が無ければ、すべて挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: x.md, dst: docs/portal/guides/x.md}, {src: y.md, dst: docs/portal/guides/y.md}]\n")
			var out bytes.Buffer
			tl.stderr = &out

			_, err := tl.loadCopyEntries()

			require.ErrorIs(t, err, errMissingSources)
			assert.Equal(t, "見つからない src:\n  - [adr] x.md\n  - [adr] y.md\n", out.String())
		})

		t.Run("無い複製元を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: x.md, dst: docs/portal/guides/x.md}]\n")
			tl.stderr = &limitedWriter{}

			_, err := tl.loadCopyEntries()

			require.ErrorIs(t, err, errWrite)
		})
	})
}

func Test_tool_copyDocument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("間のディレクトリを作って複製する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": "# A\n"}, nil)

			err := tl.copyDocument(copyEntry{section: "adr", src: "a.md", dst: "docs/portal/guides/x/y/a.md"}, "out")

			require.NoError(t, err)
			assert.Equal(t, "# A\n", contentOf(t, tl, "out/x/y/a.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複製元を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := newTool(t, nil, nil).copyDocument(copyEntry{src: "a.md", dst: "docs/portal/guides/a.md"}, "out")

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("複製元がリポジトリの外を指すリンクなら、複製先を作らずに失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, nil, nil)
			linkOutside(t, tl, "linked.md")

			err := tl.copyDocument(copyEntry{src: "linked.md", dst: "docs/portal/guides/a.md"}, "out")

			var pathError *os.PathError
			require.ErrorAs(t, err, &pathError)
			assert.NoDirExists(t, tl.path("out"))
		})

		t.Run("間のディレクトリを作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": "", "out": ""}, nil)

			err := tl.copyDocument(copyEntry{src: "a.md", dst: "docs/portal/guides/a.md"}, "out")

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "create the directory of out/a.md")
		})

		t.Run("複製先がディレクトリなら失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": ""}, nil)
			makeDir(t, tl, "out/a.md")

			err := tl.copyDocument(copyEntry{src: "a.md", dst: "docs/portal/guides/a.md"}, "out")

			require.ErrorIs(t, err, syscall.EISDIR)
			require.ErrorContains(t, err, "write out/a.md")
		})

		t.Run("複製を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": ""}, nil)
			tl.stdout = &limitedWriter{}

			err := tl.copyDocument(copyEntry{src: "a.md", dst: "docs/portal/guides/a.md"}, "out")

			require.ErrorIs(t, err, errWrite)
		})
	})
}

func Test_tool_missingSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全て存在すれば空を返す", func(t *testing.T) {
			t.Parallel()

			missing, err := newTool(t, map[string]string{"a.md": ""}, nil).missingSources([]copyEntry{{src: "a.md"}})

			require.NoError(t, err)
			assert.Empty(t, missing)
		})

		t.Run("対が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			missing, err := newTool(t, nil, nil).missingSources(nil)

			require.NoError(t, err)
			assert.Empty(t, missing)
		})

		t.Run("存在しない src だけを返す", func(t *testing.T) {
			t.Parallel()

			missing, err := newTool(t, map[string]string{"a.md": ""}, nil).missingSources([]copyEntry{{src: "a.md"}, {src: "b.md"}})

			require.NoError(t, err)
			assert.Equal(t, []copyEntry{{src: "b.md"}}, missing)
		})
		t.Run("全て存在しなければ全件を返す", func(t *testing.T) {
			t.Parallel()

			missing, err := newTool(t, nil, nil).missingSources([]copyEntry{{src: "a.md"}, {src: "b.md"}})

			require.NoError(t, err)
			assert.Equal(t, []copyEntry{{src: "a.md"}, {src: "b.md"}}, missing)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).missingSources([]copyEntry{{src: invalidName}})

			require.ErrorIs(t, err, syscall.EINVAL)
		})
	})
}

func Test_tool_checkSourcesSurvive(t *testing.T) {
	t.Parallel()

	entries := []copyEntry{{section: "adr", src: "a.md"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出力ディレクトリの外にある複製元を通す", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": "", "out/old.md": ""}, nil)

			require.NoError(t, tl.checkSourcesSurvive(entries, "out"))
		})

		t.Run("出力ディレクトリがまだ無ければ通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, newTool(t, nil, nil).checkSourcesSurvive(entries, "out"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクの指す先が出力ディレクトリの中なら、section と src を挙げて拒む", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"out/x/old.md": ""}, nil)
			require.NoError(t, os.Symlink("out/x/old.md", tl.path("a.md")))

			err := tl.checkSourcesSurvive(entries, "out")

			require.ErrorIs(t, err, errSourceInsideOutput)
			require.ErrorContains(t, err, "[adr] a.md")
		})

		t.Run("出力ディレクトリを確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := newTool(t, nil, nil).checkSourcesSurvive(entries, invalidName)

			require.ErrorIs(t, err, syscall.EINVAL)
			require.ErrorContains(t, err, "stat ")
		})

		t.Run("複製元をたどれなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"out/old.md": ""}, nil)

			err := tl.checkSourcesSurvive(entries, "out")

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "resolve a.md")
		})
	})
}

func Test_isUnder(t *testing.T) {
	t.Parallel()

	under := func(t *testing.T, tl tool, name, directory string) bool {
		t.Helper()

		info, err := os.Stat(tl.path(directory))
		require.NoError(t, err)
		got, err := isUnder(tl.path(name), info)
		require.NoError(t, err)

		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("深い所にあるファイルも、下にあると判断する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"out/x/y/a.md": ""}, nil)

			assert.True(t, under(t, tl, "out/x/y/a.md", "out"))
		})

		t.Run("名前の前半が同じだけのフォルダを、下にあると判断しない", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"out/a.md": "", "out-2/a.md": ""}, nil)

			assert.False(t, under(t, tl, "out-2/a.md", "out"))
		})

		t.Run("directory がリンクでも、指す先で判断する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"real/a.md": ""}, nil)
			require.NoError(t, os.Symlink("real", tl.path("out")))

			assert.True(t, under(t, tl, "real/a.md", "out"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("name が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := isUnder(filepath.Join(t.TempDir(), "missing.md"), nil)

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_tool_readSource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を返す", func(t *testing.T) {
			t.Parallel()

			body, err := newTool(t, map[string]string{"a.md": "# A"}, nil).readSource("a.md")

			require.NoError(t, err)
			assert.Equal(t, "# A", string(body))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの外を指すリンクなら、読まずに失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, nil, nil)
			linkOutside(t, tl, "linked.md")

			body, err := tl.readSource("linked.md")

			require.ErrorContains(t, err, "read linked.md")
			assert.Empty(t, body)
		})

		t.Run("リポジトリの中を指すリンクでも、絶対パスで書かれていれば失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": "# A"}, nil)
			require.NoError(t, os.Symlink(tl.path("a.md"), tl.path("linked.md")))

			_, err := tl.readSource("linked.md")

			var pathError *os.PathError
			require.ErrorAs(t, err, &pathError)
		})

		t.Run("リポジトリを開けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := tool{root: filepath.Join(t.TempDir(), "missing")}.readSource("a.md")

			require.ErrorContains(t, err, "open the repository root")
		})
	})
}

func Test_tool_openRoot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根を開く", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": "# A"}, nil)

			root, err := tl.openRoot()
			require.NoError(t, err)
			t.Cleanup(func() { _ = root.Close() })

			assert.Equal(t, tl.root, root.Name())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := tool{root: filepath.Join(t.TempDir(), "missing")}.openRoot()

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_tool_isFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルなら true を返す", func(t *testing.T) {
			t.Parallel()

			found, err := newTool(t, map[string]string{"a.md": ""}, nil).isFile("a.md")

			require.NoError(t, err)
			assert.True(t, found)
		})

		t.Run("フォルダか、無ければ false を返す", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/a.md": ""}, nil)

			folder, err := tl.isFile("docs")
			require.NoError(t, err)
			missing, err := tl.isFile("b.md")
			require.NoError(t, err)

			assert.False(t, folder)
			assert.False(t, missing)
		})

		t.Run("リポジトリの中を指すリンクなら、指している先を見る", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": ""}, nil)
			require.NoError(t, os.Symlink("a.md", tl.path("linked.md")))

			found, err := tl.isFile("linked.md")

			require.NoError(t, err)
			assert.True(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確かめられなければ、無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).isFile(invalidName)

			require.ErrorIs(t, err, syscall.EINVAL)
		})

		t.Run("リポジトリの外を指すリンクなら失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, nil, nil)
			linkOutside(t, tl, "linked.md")

			_, err := tl.isFile("linked.md")

			require.ErrorContains(t, err, "stat linked.md")
		})

		t.Run("リポジトリを開けなければ、無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := tool{root: filepath.Join(t.TempDir(), "missing")}.isFile("a.md")

			require.ErrorContains(t, err, "open the repository root")
		})
	})
}

func Test_checkEntries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複製元と複製先が範囲の中で、複製先が重ならなければ通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkEntries([]copyEntry{
				{section: "adr", src: "docs/adr/0001.md", dst: "docs/portal/guides/a.md"},
				{section: "guide", src: "b.md", dst: "docs/portal/guides/x/b.md"},
			}))
		})

		t.Run("複製対象が空でも通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkEntries(nil))
		})

		t.Run("複製元が同じでも複製先が違えば通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"},
				{section: "guide", src: "a.md", dst: "docs/portal/guides/copy-of-a.md"},
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ section 内で複製先が重なれば拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"},
				{section: "adr", src: "b.md", dst: "docs/portal/guides/a.md"},
			})

			require.ErrorIs(t, err, errDuplicateDestination)
			require.ErrorContains(t, err, "docs/portal/guides/a.md")
		})

		t.Run("別の section と複製先が重なれば衝突相手を示して拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"},
				{section: "guide", src: "b.md", dst: "docs/portal/guides/a.md"},
			})

			require.ErrorIs(t, err, errDuplicateDestination)
			require.ErrorContains(t, err, "[guide] docs/portal/guides/a.md（先に使っているのは [adr] の a.md）")
		})

		t.Run("書き方が違っても、同じ複製先なら拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"},
				{section: "guide", src: "b.md", dst: "./docs/portal/guides/x/../a.md"},
			})

			require.ErrorIs(t, err, errDuplicateDestination)
		})

		t.Run("親を辿って外へ出る複製先を拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{{section: "adr", src: "a.md", dst: "docs/portal/guides/../../../etc/passwd"}})

			require.ErrorIs(t, err, errOutsideOutput)
		})

		t.Run("接頭辞が一致するだけの別ディレクトリを拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{{section: "adr", src: "a.md", dst: "docs/portal/guides-backup/a.md"}})

			require.ErrorIs(t, err, errOutsideOutput)
		})

		t.Run("出力ディレクトリそのものを指す複製先を拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{{section: "adr", src: "a.md", dst: "docs/portal/guides"}})

			require.ErrorIs(t, err, errOutsideOutput)
		})

		t.Run("親を辿ってリポジトリ外へ出る複製元を拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{{section: "adr", src: "../../../../etc/hosts", dst: "docs/portal/guides/a.md"}})

			require.ErrorIs(t, err, errOutsideRepository)
		})

		t.Run("リポジトリの根そのものを指す複製元を拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{{section: "adr", src: ".", dst: "docs/portal/guides/a.md"}})

			require.ErrorIs(t, err, errOutsideRepository)
		})

		t.Run("大文字と小文字だけが違う複製先を拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/A.md"},
				{section: "adr", src: "b.md", dst: "docs/portal/guides/a.md"},
			})

			require.ErrorIs(t, err, errDuplicateDestination)
		})

		t.Run("ほかの文書の下を指す複製先を拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"},
				{section: "guide", src: "b.md", dst: "docs/portal/guides/a.md/b.md"},
			})

			require.ErrorIs(t, err, errNestedDestination)
		})
	})
}

func Test_checkNesting(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じフォルダに並ぶだけなら通す", func(t *testing.T) {
			t.Parallel()

			first := copyEntry{section: "adr", src: "a.md", dst: "docs/portal/guides/x/a.md"}
			second := copyEntry{section: "adr", src: "b.md", dst: "docs/portal/guides/x/b.md"}

			require.NoError(t, checkNesting([]copyEntry{first, second}, map[string]copyEntry{first.dst: first, second.dst: second}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何段か下でも、書かれた順や大文字と小文字によらず、両方を示して拒否する", func(t *testing.T) {
			t.Parallel()

			below := copyEntry{section: "guide", src: "b.md", dst: "docs/portal/guides/A.md/x/b.md"}
			above := copyEntry{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"}

			err := checkNesting([]copyEntry{below, above}, map[string]copyEntry{"docs/portal/guides/a.md/x/b.md": below, above.dst: above})

			require.ErrorIs(t, err, errNestedDestination)
			require.ErrorContains(t, err, "[adr] docs/portal/guides/a.md（下に置くのは [guide] の docs/portal/guides/A.md/x/b.md）")
		})
	})
}

func Test_formatSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("section を添えた一覧行にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "  - [guides] docs/a.md\n  - [adr] docs/b.md", formatSources([]copyEntry{
				{section: "guides", src: "docs/a.md"}, {section: "adr", src: "docs/b.md"},
			}))
		})

		t.Run("空なら空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, formatSources(nil))
		})
	})
}

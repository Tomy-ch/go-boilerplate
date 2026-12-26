package main

import (
	"bytes"
	"os"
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
			assert.FileExists(t, tl.path(staleGuide))
		})

		t.Run("始まりを報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.stdout = &limitedWriter{}

			require.ErrorIs(t, tl.generateGuides(), errWrite)
		})

		t.Run("出力ディレクトリを消せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.getenv = func(string) string { return invalidName }

			require.ErrorContains(t, tl.generateGuides(), "remove ")
		})

		t.Run("消した後の報告ができなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n")
			tl.stdout = &limitedWriter{left: 1}

			require.ErrorIs(t, tl.generateGuides(), errWrite)
		})

		t.Run("複製の途中で書けなくなれば失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGuidesTool(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}, {src: a.md, dst: docs/portal/guides/a.md/b.md}]\n")

			require.ErrorContains(t, tl.generateGuides(), "create the directory of ")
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

		t.Run("間のディレクトリを作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": "", "out": ""}, nil)

			err := tl.copyDocument(copyEntry{src: "a.md", dst: "docs/portal/guides/a.md"}, "out")

			require.ErrorContains(t, err, "create the directory of out/a.md")
		})

		t.Run("複製先がディレクトリなら失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"a.md": ""}, nil)
			makeDir(t, tl, "out/a.md")

			err := tl.copyDocument(copyEntry{src: "a.md", dst: "docs/portal/guides/a.md"}, "out")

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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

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
			assert.Len(t, missing, 2)
		})

		t.Run("有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).missingSources([]copyEntry{{src: invalidName}})

			require.ErrorContains(t, err, "stat ")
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確かめられなければ、無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).isFile(invalidName)

			require.Error(t, err)
			assert.NotErrorIs(t, err, os.ErrNotExist)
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
			assert.ErrorContains(t, err, "docs/portal/guides/a.md")
		})

		t.Run("別の section と複製先が重なれば衝突相手を示して拒否する", func(t *testing.T) {
			t.Parallel()

			err := checkEntries([]copyEntry{
				{section: "adr", src: "a.md", dst: "docs/portal/guides/a.md"},
				{section: "guide", src: "b.md", dst: "docs/portal/guides/a.md"},
			})

			require.ErrorIs(t, err, errDuplicateDestination)
			assert.ErrorContains(t, err, "[guide] docs/portal/guides/a.md（先に使っているのは [adr] の a.md）")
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

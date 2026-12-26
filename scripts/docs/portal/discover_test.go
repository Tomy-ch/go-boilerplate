package main

import (
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_tool_discover(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("docs/ の下のディレクトリを名前の順に、直下の Markdown と分けて返す", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{
				"docs/design/b.md": "", "docs/adr/a.md": "", "docs/godoc/index.html": "", "docs/rules.md": "", "docs/note.txt": "",
			}, nil)

			docs, err := tl.discover()

			require.NoError(t, err)
			assert.Equal(t, discoveredDocs{
				directories: []discoveredDirectory{
					{name: "adr", files: []string{"a.md"}},
					{name: "design", files: []string{"b.md"}},
					{name: "godoc", hasIndexHTML: true},
				},
				rootFiles: []string{"rules.md"},
			}, docs)
		})

		t.Run("portal と ja は section にしない", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/a.md": "", "docs/ja/a.md": ""}, nil)

			docs, err := tl.discover()

			require.NoError(t, err)
			assert.Empty(t, docs.directories)
		})

		t.Run("spec の domain と usecase は、別の section として入れ子の文書まで拾う", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{
				"docs/spec/README.md": "", "docs/spec/domain/product/category.md": "", "docs/spec/usecase/order.md": "",
			}, nil)

			docs, err := tl.discover()

			require.NoError(t, err)
			assert.Equal(t, []discoveredDirectory{
				{name: "spec", files: []string{"README.md"}},
				{name: "spec/domain", files: []string{"product/category.md"}},
				{name: "spec/usecase", files: []string{"order.md"}},
			}, docs.directories)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("docs が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).discover()

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("spec の下の有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, map[string]string{"docs/spec": ""}, nil).discover()

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "stat docs/spec/domain")
		})

		t.Run("ディレクトリを調べられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, map[string]string{"docs/spec/domain": ""}, nil).discover()

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "stat docs/spec/domain/index.html")
		})
	})
}

func Test_tool_discoverDirectory(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("index.html の有無と Markdown を返す", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/godoc/index.html": "", "docs/godoc/README.md": "", "docs/godoc/sub/a.md": ""}, nil)

			directory, err := tl.discoverDirectory("godoc")

			require.NoError(t, err)
			assert.Equal(t, discoveredDirectory{name: "godoc", hasIndexHTML: true, files: []string{"README.md"}}, directory)
		})

		t.Run("spec の下では入れ子の文書まで拾う", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/spec/domain/x/a.md": ""}, nil)

			directory, err := tl.discoverDirectory("spec/domain")

			require.NoError(t, err)
			assert.Equal(t, []string{"x/a.md"}, directory.files)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("index.html の有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, map[string]string{"docs/adr": ""}, nil).discoverDirectory("adr")

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "stat docs/adr/index.html")
		})

		t.Run("ディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).discoverDirectory("adr")

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_tool_markdownIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子を辿り、整列して返す", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"d/z.md": "", "d/a/b/c.md": "", "d/m.md": "", "d/a/x.txt": ""}, nil)

			files, err := tl.markdownIn("d", true)

			require.NoError(t, err)
			assert.Equal(t, []string{"a/b/c.md", "m.md", "z.md"}, files)
		})

		t.Run("入れ子を辿らない指定なら、直下だけを返す", func(t *testing.T) {
			t.Parallel()

			files, err := newTool(t, map[string]string{"d/z.md": "", "d/a/c.md": ""}, nil).markdownIn("d", false)

			require.NoError(t, err)
			assert.Equal(t, []string{"z.md"}, files)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).markdownIn("d", true)

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("入れ子のディレクトリを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に関わらず読めるため、読めないディレクトリを作れない")
			}
			tl := newTool(t, map[string]string{"d/a/c.md": ""}, nil)
			require.NoError(t, os.Chmod(tl.path("d/a"), 0))
			t.Cleanup(func() { _ = os.Chmod(tl.path("d/a"), 0o700) }) //nolint:gosec // G302: 後片付けのため、消せる権限へ戻す

			_, err := tl.markdownIn("d", true)

			require.ErrorIs(t, err, os.ErrPermission)
		})
	})
}

func Test_tool_list(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を返す", func(t *testing.T) {
			t.Parallel()

			entries, err := newTool(t, map[string]string{"d/a.md": "", "d/b.md": ""}, nil).list("d")

			require.NoError(t, err)
			require.Len(t, entries, 2)
			assert.Equal(t, []string{"a.md", "b.md"}, []string{entries[0].Name(), entries[1].Name()})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無ければ、名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).list("d")

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "read d")
		})
	})
}

func Test_markdownNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Markdown を対象にする", func(t *testing.T) {
			t.Parallel()

			entries, err := newTool(t, map[string]string{"d/index.md": ""}, nil).list("d")

			require.NoError(t, err)
			assert.Equal(t, []string{"index.md"}, markdownNames(entries))
		})

		t.Run("Markdown 以外は対象にしない", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"d/index.html": "", "d/notes.md.bak": ""}, nil)
			makeDir(t, tl, "d/folder.md")
			entries, err := tl.list("d")

			require.NoError(t, err)
			assert.Empty(t, markdownNames(entries))
		})
	})
}

func Test_isSectionDirectory(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常のディレクトリは section にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isSectionDirectory("get-started"))
		})

		t.Run("ビューアー自身の生成先は section にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isSectionDirectory("portal"))
		})

		t.Run("翻訳ツリーは section にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isSectionDirectory("ja"))
		})
	})
}

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// invalidName は、有無を確かめることもできないファイル名。
const invalidName = "a\x00b"

var errWrite = xerrors.New("書けません")

// limitedWriter は、left 回だけ書けて、その後は失敗する書き込み先。
type limitedWriter struct {
	left int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.left == 0 {
		return 0, errWrite
	}
	w.left--

	return len(p), nil
}

// newTool は、files を置いた一時のディレクトリを根にした tool を返す。環境変数は env だけが見える。
func newTool(t *testing.T, files, env map[string]string) tool {
	t.Helper()

	root := t.TempDir()
	for name, body := range files {
		target := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
		require.NoError(t, os.WriteFile(target, []byte(body), 0o600))
	}

	return tool{
		root:   root,
		getenv: func(key string) string { return env[key] },
		stdout: io.Discard,
		stderr: io.Discard,
	}
}

func makeDir(t *testing.T, tl tool, name string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(tl.path(name), 0o750))
}

func contentOf(t *testing.T, tl tool, name string) string {
	t.Helper()

	body, err := os.ReadFile(tl.path(name))
	require.NoError(t, err)

	return string(body)
}

func Test_tool_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("guides は文書を複製する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{
				manifestFile:    "adr:\n  - {src: docs/adr/a.md, dst: docs/portal/guides/a.md}\n",
				"docs/adr/a.md": "# A\n",
			}, nil)

			require.NoError(t, tl.run(context.Background(), []string{"guides"}))
			assert.Equal(t, "# A\n", contentOf(t, tl, "docs/portal/guides/a.md"))
		})

		t.Run("docs-json は目次のデータを作る", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: "{}\n", "docs/adr/a.md": "# A\n"}, nil)

			require.NoError(t, tl.run(context.Background(), []string{"docs-json"}))
			assert.Contains(t, contentOf(t, tl, "docs/portal/docs.json"), `"source": "docs/adr/a.md"`)
		})

		t.Run("index は目次のページを作る", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/docs.json": navigationJSON}, githubEnv)

			require.NoError(t, tl.run(context.Background(), []string{"index"}))
			assert.Contains(t, contentOf(t, tl, "docs/portal/index.html"), "<!doctype html>")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("副コマンドが無ければ使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, tool{}.run(context.Background(), nil), errUsage)
		})

		t.Run("副コマンドが 2 つあれば使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, tool{}.run(context.Background(), []string{"guides", "index"}), errUsage)
		})

		t.Run("知らない副コマンドなら使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, tool{}.run(context.Background(), []string{"all"}), errUsage)
		})
	})
}

func Test_tool_docsDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数で docs の場所を差し替える", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, nil, map[string]string{"PORTAL_DOCS_DIR": "out/docs"})

			assert.Equal(t, "out/docs", tl.docsDir())
		})

		t.Run("指定が無いか空なら docs を使う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "docs", newTool(t, nil, nil).docsDir())
			assert.Equal(t, "docs", newTool(t, nil, map[string]string{"PORTAL_DOCS_DIR": ""}).docsDir())
		})
	})
}

func Test_tool_path(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パスは根から見た場所にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, filepath.Join("work", "docs", "a.md"), tool{root: "work"}.path("docs/a.md"))
		})

		t.Run("絶対パスはそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "/srv/docs", tool{root: "work"}.path("/srv/docs"))
		})
	})
}

func Test_tool_read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を返す", func(t *testing.T) {
			t.Parallel()

			body, err := newTool(t, map[string]string{"a.md": "# A"}, nil).read("a.md")

			require.NoError(t, err)
			assert.Equal(t, "# A", string(body))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無ければ、名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).read("a.md")

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.ErrorContains(t, err, "read a.md")
		})
	})
}

func Test_tool_write(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を書き、誰でも読める権限にする", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, nil, nil)

			require.NoError(t, tl.write("a.md", []byte("# A")))
			assert.Equal(t, "# A", contentOf(t, tl, "a.md"))
			info, err := os.Stat(tl.path("a.md"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o044), info.Mode().Perm()&0o044)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置く場所が無ければ、名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			err := newTool(t, nil, nil).write("missing/a.md", nil)

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.ErrorContains(t, err, "write missing/a.md")
		})
	})
}

func Test_tool_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在れば true を返す", func(t *testing.T) {
			t.Parallel()

			found, err := newTool(t, map[string]string{"a.md": ""}, nil).exists("a.md")

			require.NoError(t, err)
			assert.True(t, found)
		})

		t.Run("無ければ false を返す", func(t *testing.T) {
			t.Parallel()

			found, err := newTool(t, nil, nil).exists("a.md")

			require.NoError(t, err)
			assert.False(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確かめられなければ、無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).exists(invalidName)

			require.Error(t, err)
			assert.NotErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_printf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書式に当てはめて書く", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, printf(&out, "%d 件\n", 2))
			assert.Equal(t, "2 件\n", out.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, printf(&limitedWriter{}, "x"), errWrite)
		})
	})
}

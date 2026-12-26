package markerbaseline

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 印をそのまま書くと、撤去の道具がこのファイルの行を本物として取り除く。
func marker(namespace, kind string) string {
	return namespace + ":" + kind
}

func everyKind(namespace string) string {
	return strings.Join([]string{
		"<!-- " + marker(namespace, "begin") + " -->",
		"<!-- " + marker(namespace, "end") + " -->",
		"x // " + marker(namespace, "line"),
		"# " + marker(namespace, "replace-begin"),
		"# " + marker(namespace, "replace-with"),
		"%% " + marker(namespace, "replace-end"),
	}, "\n")
}

func write(t *testing.T, root, rel, content string) string {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))

	return name
}

func read(t *testing.T, name string) string {
	t.Helper()

	content, err := os.ReadFile(name) //nolint:gosec // テストが作ったか、このリポジトリに在るファイル
	require.NoError(t, err)

	return string(content)
}

func Test_CountLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("boilerplate-only の全種類を数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 6, CountLines(everyKind("boilerplate-only")))
		})

		t.Run("sample-api の全種類を数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 6, CountLines(everyKind("sample-api")))
		})

		t.Run("doc-pair の全種類を数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 6, CountLines(everyKind("doc-pair")))
		})

		t.Run("lang-choice の全種類を数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 6, CountLines(everyKind("lang-choice")))
		})

		t.Run("1 行に印が 2 つ在っても 1 行と数える", func(t *testing.T) {
			t.Parallel()

			line := "# " + marker("sample-api", "line") + " # " + marker("doc-pair", "line")

			assert.Equal(t, 1, CountLines(line))
		})

		t.Run("コメント記号の無い同じ文字列を数えない", func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, CountLines("| `"+marker("boilerplate-only", "line")+"` | 行末コメント |"))
		})

		t.Run("種類の無い印と、別名の印を数えない", func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, CountLines("<!-- sample-api -->"))
			assert.Zero(t, CountLines("# "+marker("setup-localize", "begin")))
		})
	})
}

func Test_IsTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常の本文を対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, IsTarget("docs/adr/README.md"))
			assert.True(t, IsTarget("docs/portal/manifest.yaml"))
		})

		t.Run("生成物を、区切りが逆でも対象から外す", func(t *testing.T) {
			t.Parallel()

			for _, prefix := range excludedPrefixes {
				assert.False(t, IsTarget(prefix+"a.md"), prefix)
			}

			assert.False(t, IsTarget(`docs\coverage\a.md`))
		})
	})
}

func Test_Scan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の在る対象のファイルだけを、行数とともに返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			marked := "# " + marker("sample-api", "line") + "\n"
			write(t, root, "a.md", marked+marked)
			write(t, root, "sub/b.go", marked)
			write(t, root, "plain.md", "text")
			write(t, root, "docs/coverage/c.md", marked)
			write(t, root, "sub/node_modules/d.js", marked)
			write(t, root, "vendor/e.go", marked)
			write(t, root, ".git/f", marked)

			got, err := Scan(root)
			require.NoError(t, err)
			assert.Equal(t, Baseline{"a.md": 2, "sub/b.go": 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("root が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Scan(filepath.Join(t.TempDir(), "absent"))
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("読めないファイルがあれば、数え漏らさずに失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限の無いファイルも読めるため、読めない状態を作れない")
			}

			root := t.TempDir()
			require.NoError(t, os.Chmod(write(t, root, "a.md", "text"), 0))

			_, err := Scan(root)
			require.ErrorIs(t, err, fs.ErrPermission)
			require.ErrorContains(t, err, "a.md を読めません")
		})
	})
}

func Test_Read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれている分布を返す", func(t *testing.T) {
			t.Parallel()

			got, err := Read(write(t, t.TempDir(), "baseline.json", `{ "a.md": 2 }`))
			require.NoError(t, err)
			assert.Equal(t, Baseline{"a.md": 2}, got)
		})

		t.Run("印の無い分布を、壊れているとはみなさない", func(t *testing.T) {
			t.Parallel()

			got, err := Read(write(t, t.TempDir(), "baseline.json", `{}`))
			require.NoError(t, err)
			assert.Equal(t, Baseline{}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無いことを見分けられる", func(t *testing.T) {
			t.Parallel()

			_, err := Read(filepath.Join(t.TempDir(), "absent.json"))
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("在るのに読めなければ、無いとはみなさない", func(t *testing.T) {
			t.Parallel()

			_, err := Read(t.TempDir())
			require.Error(t, err)
			require.NotErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("JSON として壊れていれば、ファイル名を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			name := write(t, t.TempDir(), "baseline.json", `{ "a.md": 2`)

			_, err := Read(name)
			require.ErrorContains(t, err, name+" を JSON として読めません")
		})

		t.Run("null", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `null`))
			require.ErrorIs(t, err, ErrShape)
		})

		t.Run("配列", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `[1]`))
			require.ErrorIs(t, err, ErrShape)
		})

		t.Run("数値", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `1`))
			require.ErrorIs(t, err, ErrShape)
		})

		t.Run("行数が文字列", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `{ "a.md": "2" }`))
			require.ErrorIs(t, err, ErrShape)
		})

		t.Run("行数が 0", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `{ "a.md": 0 }`))
			require.ErrorIs(t, err, ErrShape)
		})

		t.Run("行数が負", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `{ "a.md": -1 }`))
			require.ErrorIs(t, err, ErrShape)
		})

		t.Run("行数が小数", func(t *testing.T) {
			t.Parallel()

			_, err := Read(write(t, t.TempDir(), "baseline.json", `{ "a.md": 1.5 }`))
			require.ErrorIs(t, err, ErrShape)
		})
	})
}

func Test_Write(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスのバイト順に並べ、2 つの空白で字下げし、改行で終える", func(t *testing.T) {
			t.Parallel()

			name := filepath.Join(t.TempDir(), "baseline.json")

			require.NoError(t, Write(name, Baseline{"b.md": 1, "a.md": 2, "B<&>.md": 3}))
			assert.Equal(t, "{\n  \"B<&>.md\": 3,\n  \"a.md\": 2,\n  \"b.md\": 1\n}\n", read(t, name))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Write(filepath.Join(t.TempDir(), "absent", "baseline.json"), Baseline{}), fs.ErrNotExist)
		})
	})
}

package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/validate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)

	return string(content)
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全部のルールの所有者を書き換え、結果を出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "go.mod @a\n")

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"--owners", "  @org/team \t @org/security "}, &stdout, io.Discard))
			assert.Equal(t, "go.mod @org/team @org/security\n", read(t, root, codeownersFile))
			assert.Contains(t, stdout.String(), "置換完了: .github/CODEOWNERS\n- 所有者: @org/team @org/security\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有者が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--owners", "  "}, io.Discard, io.Discard), validate.ErrNoOwners)
		})

		t.Run("所有者の形をしていない値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--owners", "team"}, io.Discard, io.Discard), validate.ErrOwner)
		})

		t.Run("余分な引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--owners", "@a", "@b"}, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("CODEOWNERS が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--owners", "@a"}, io.Discard, io.Discard), fs.ErrNotExist)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "go.mod @a\n")

			require.ErrorIs(t, run(root, []string{"--owners", "@b"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_replace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dry-run では書かない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "go.mod @a\n")

			report, err := replace(root, "@b", true)
			require.NoError(t, err)
			assert.Contains(t, report, "ドライラン: ")
			assert.Equal(t, "go.mod @a\n", read(t, root, codeownersFile))
		})

		t.Run("見分けられなかった行の番号を出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "[My Team]\ngo.mod @a\nfoo\\ bar.txt @a\n")

			report, err := replace(root, "@b", false)
			require.NoError(t, err)
			assert.Contains(t, report, "未置換の行: 1, 3（")
		})

		t.Run("変更が無くても、見分けられなかった行の番号を出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "[My Team]\ngo.mod @a\n")

			report, err := replace(root, "@a", false)
			require.NoError(t, err)
			assert.Contains(t, report, "未置換の行: 1（")
			assert.Contains(t, report, "変更はありません")
		})

		t.Run("既に同じ所有者なら、変更が無いと返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "go.mod @a\n")

			report, err := replace(root, "@a", false)
			require.NoError(t, err)
			assert.Equal(t, "既に指定の所有者のため変更はありません。\n", report)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルールが 1 つも無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, codeownersFile, "# 見出しだけ\n\n/vendor/\n")

			_, err := replace(root, "@a", false)
			require.ErrorIs(t, err, errNoRules)
		})
	})
}

func Test_replaceOwners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パターンと区切りの空白を残して、所有者の欄だけを変える", func(t *testing.T) {
			t.Parallel()

			got, err := replaceOwners("go.mod          @a\n", "@org/team")
			require.NoError(t, err)
			assert.Equal(t, "go.mod          @org/team\n", got.content)
		})

		t.Run("複数の所有者とメールアドレスを 1 つの欄として変える", func(t *testing.T) {
			t.Parallel()

			got, err := replaceOwners("*.go @a owner@example.com @c\n", "@org/team")
			require.NoError(t, err)
			assert.Equal(t, "*.go @org/team\n", got.content)
		})

		t.Run("行末のコメントを残す", func(t *testing.T) {
			t.Parallel()

			got, err := replaceOwners("go.mod @a  # 供給網\n", "@org/team")
			require.NoError(t, err)
			assert.Equal(t, "go.mod @org/team  # 供給網\n", got.content)
		})

		t.Run("CRLF の行は CR を残す", func(t *testing.T) {
			t.Parallel()

			got, err := replaceOwners("go.mod @a\r\ngo.sum @b\r\n", "@org/team")
			require.NoError(t, err)
			assert.Equal(t, "go.mod @org/team\r\ngo.sum @org/team\r\n", got.content)
			assert.Empty(t, got.skipped)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメント、空行、所有者を持たない行は変えない", func(t *testing.T) {
			t.Parallel()

			got, err := replaceOwners("# 例: @old/team\n\n/vendor/\ngo.mod @a\n", "@org/team")
			require.NoError(t, err)
			assert.Equal(t, "# 例: @old/team\n\n/vendor/\ngo.mod @org/team\n", got.content)
			assert.Empty(t, got.skipped)
		})

		t.Run("空白をエスケープしたパターンと複数の語の見出しは、変えずに行番号を返す", func(t *testing.T) {
			t.Parallel()

			got, err := replaceOwners("foo\\ bar.txt @a\n[My Team]\ngo.mod @b\n", "@org/team")
			require.NoError(t, err)
			assert.Equal(t, "foo\\ bar.txt @a\n[My Team]\ngo.mod @org/team\n", got.content)
			assert.Equal(t, []string{"1", "2"}, got.skipped)
		})

		t.Run("変えたルールが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := replaceOwners("/vendor/\n", "@org/team")
			require.ErrorIs(t, err, errNoRules)
		})
	})
}

func Test_hasOwnerField(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空白で区切られた語が 2 つ以上あれば真になる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasOwnerField("go.mod @a"))
			assert.True(t, hasOwnerField("go.mod\t@a"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメント、空行、パターンだけの行は偽になる", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasOwnerField("  # go.mod @a"))
			assert.False(t, hasOwnerField(""))
			assert.False(t, hasOwnerField("/vendor/  "))
		})
	})
}

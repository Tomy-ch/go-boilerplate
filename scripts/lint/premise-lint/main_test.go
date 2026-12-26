package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

type unreadableFS struct{ fstest.MapFS }

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

func (unreadableFS) ReadFile(string) ([]byte, error) { return nil, fs.ErrPermission }

func document(content string) fstest.MapFS {
	return fstest.MapFS{"docs/rules.md": {Data: []byte(content)}}
}

func replaced(upstream, escrow string) string {
	return lines(
		html("boilerplate-only:replace-begin"), upstream,
		html("boilerplate-only:replace-with"), html("= "+escrow),
		html("boilerplate-only:replace-end"),
	)
}

func Test_allowances(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての宣言が、対象と理由を持ち、前提の言い回しに当たる", func(t *testing.T) {
			t.Parallel()

			for _, entry := range allowances {
				assert.NotEmpty(t, entry.file)
				assert.NotEmpty(t, entry.reason, entry.file)
				assert.NotEmpty(t, premisePhrases(entry.contains), entry.file)
			}
		})
	})
}

func Test_findingsError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件数・場所・抜粋・直し方を並べる", func(t *testing.T) {
			t.Parallel()

			text := findingsError{{"a.md", 2, "  this template  "}}.Error()
			assert.Contains(t, text, "✗ premise-lint: 1 件\n\n  a.md:2\n    this template\n\n")
			assert.Contains(t, text, "allowances.go")
		})
	})
}

func Test_excerpt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後の空白を落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a b", excerpt("  a b "))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長い行を、文字の途中で切らずに詰める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, strings.Repeat("あ", excerptLength), excerpt(strings.Repeat("あ", excerptLength+1)))
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前提が無ければ成功を書く", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer
			require.NoError(t, run(document("Normal.\n"), nil, &stdout))
			assert.Equal(t, "✓ premise-lint: テンプレート作成後も残る文書に失効予定の前提はありません\n", stdout.String())
		})

		t.Run("差し替えで消える側の前提を通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run(document(replaced("this template", "general")), nil, io.Discard))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前提があれば、成功を書かずにそれを返す", func(t *testing.T) {
			t.Parallel()

			var (
				stdout   bytes.Buffer
				findings findingsError
			)
			require.ErrorAs(t, run(document("x\nthis template\n"), nil, &stdout), &findings)
			assert.Equal(t, findingsError{{"docs/rules.md", 2, "this template"}}, findings)
			assert.Empty(t, stdout.String())
		})

		t.Run("差し替えで残る側の前提を返す", func(t *testing.T) {
			t.Parallel()

			var findings findingsError
			require.ErrorAs(t, run(document(replaced("general", "this template")), nil, io.Discard), &findings)
			assert.Equal(t, findingsError{{"docs/rules.md", 1, "this template"}}, findings)
		})

		t.Run("対象の文書が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(fstest.MapFS{"README.md": {}}, nil, io.Discard), errNoDocuments)
		})

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(unreadableFS{document("")}, nil, io.Discard), fs.ErrPermission)
		})

		t.Run("書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(document(""), nil, failingWriter{}), errWrite)
		})
	})
}

func Test_listDocuments(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得物と生成物の置き場を除いて、対象の文書を返す", func(t *testing.T) {
			t.Parallel()

			documents, err := listDocuments(fstest.MapFS{
				"docs/rules.md":                   {},
				"docs/coverage/a.md":              {},
				"internal/a/README.md":            {},
				"internal/node_modules/README.md": {},
				"vendor/a.md":                     {},
				"scripts/README.md":               {},
			})
			require.NoError(t, err)
			assert.Equal(t, []string{"docs/rules.md", "internal/a/README.md"}, documents)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := listDocuments(os.DirFS(filepath.Join(t.TempDir(), "none")))
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("1 件も無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := listDocuments(fstest.MapFS{})
			require.ErrorIs(t, err, errNoDocuments)
		})
	})
}

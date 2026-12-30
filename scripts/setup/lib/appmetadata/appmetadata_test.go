package appmetadata

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/textline"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Fields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象ごとに、探す行と書く行を決め、env の直下の .env で始まる通常のファイルだけを挙げる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "env/.env.d"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(root, "env/.env"), nil, 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(root, "env/README.md"), nil, 0o600))
			require.NoError(t, os.Symlink(".env", filepath.Join(root, "env/.env.link")))

			got, err := Fields(root, Values{AppName: "a", OpenAPITitle: "b", CopilotTitle: "c"})
			require.NoError(t, err)
			assert.Equal(t, []Field{
				{File: "env/.env", Name: AppName, Line: textline.Line{Prefix: "APP_NAME=", Text: "APP_NAME=a"}},
				{File: openapiFile, Name: "info.title", Line: textline.Line{Prefix: "  title: ", Text: "  title: b"}},
				{File: copilotFile, Name: "先頭の見出し", Line: textline.Line{Prefix: "# ", Text: "# c"}},
			}, got)
		})

		t.Run("このリポジトリに、書く行が全部ある", func(t *testing.T) {
			t.Parallel()

			dir, err := os.Getwd()
			require.NoError(t, err)
			root, err := reporoot.From(dir)
			require.NoError(t, err)

			fields, err := Fields(root, Values{})
			require.NoError(t, err)
			assert.Greater(t, len(fields), 2)

			for _, field := range fields {
				content, err := fs.ReadFile(os.DirFS(root), field.File)
				require.NoError(t, err)

				_, found := textline.First(string(content), field.Line.Prefix)
				assert.True(t, found, field.File)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("env のディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Fields(t.TempDir(), Values{})
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_field(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("探す文字列に値を続けた行を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, Field{File: "a", Name: "b", Line: textline.Line{Prefix: "c=", Text: "c=d"}}, field("a", "b", "c=", "d"))
		})
	})
}

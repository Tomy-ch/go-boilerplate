package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/cliargs"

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

func newTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, "env/.env", "DB_HOST=db\nAPP_NAME=old\nMOCK_APP_NAME=old\n")
	write(t, root, "env/.env.ci", "APP_NAME=old\n")
	write(t, root, "env/README.md", "APP_NAME=old\n")
	write(t, root, "env/nested/.env", "APP_NAME=old\n")
	write(t, root, "other/.env", "APP_NAME=old\n")
	write(t, root, openapiFile, "title: root\ninfo:\n  title: old\npaths:\n    title: 一覧\n")
	write(t, root, copilotFile, "# old\n\n## 下位\n")

	return root
}

func arguments() []string {
	return []string{"--app-name", "new app", "--openapi-title", "New API", "--copilot-title", "New Copilot"}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("env、OpenAPI、Copilot の指示書を書き換え、書き換えたファイルを出す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			var stdout bytes.Buffer

			require.NoError(t, run(root, arguments(), &stdout, io.Discard))
			assert.Equal(t, "DB_HOST=db\nAPP_NAME=new app\nMOCK_APP_NAME=old\n", read(t, root, "env/.env"))
			assert.Equal(t, "APP_NAME=new app\n", read(t, root, "env/.env.ci"))
			assert.Equal(t, "title: root\ninfo:\n  title: New API\npaths:\n    title: 一覧\n", read(t, root, openapiFile))
			assert.Equal(t, "# New Copilot\n\n## 下位\n", read(t, root, copilotFile))
			assert.Contains(t, stdout.String(), "置換完了: 4ファイル\n- env/.env\n- env/.env.ci\n- "+openapiFile+"\n- "+copilotFile+"\n")
			assert.Contains(t, stdout.String(), "make gen-api")
		})

		t.Run("env の直下の .env で始まるファイルのほかは開かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			require.NoError(t, run(root, arguments(), io.Discard, io.Discard))
			assert.Equal(t, "APP_NAME=old\n", read(t, root, "env/README.md"))
			assert.Equal(t, "APP_NAME=old\n", read(t, root, "env/nested/.env"))
			assert.Equal(t, "APP_NAME=old\n", read(t, root, "other/.env"))
		})

		t.Run("--dry-run では書かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			var stdout bytes.Buffer

			require.NoError(t, run(root, append(arguments(), "--dry-run"), &stdout, io.Discard))
			assert.Equal(t, "APP_NAME=old\n", read(t, root, "env/.env.ci"))
			assert.Contains(t, read(t, root, openapiFile), "  title: old\n")
			assert.Contains(t, read(t, root, copilotFile), "# old\n")
			assert.Contains(t, stdout.String(), "ドライラン: 4ファイル\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3 つの値のどれかが無ければ拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), arguments()[2:], io.Discard, io.Discard), errRequired)
			require.ErrorIs(t, run(t.TempDir(), arguments()[:4], io.Discard, io.Discard), errRequired)
			require.ErrorIs(t, run(t.TempDir(), append(arguments()[:2], arguments()[4:]...), io.Discard, io.Discard), errRequired)
		})

		t.Run("余分な引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), append(arguments(), "extra"), io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(newTree(t), arguments(), brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_replace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既に置き換わっていれば、変更が無いと返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			given := metadata{appName: "a", openapiTitle: "b", copilotTitle: "c"}

			_, err := replace(root, given, false)
			require.NoError(t, err)

			report, err := replace(root, given, false)
			require.NoError(t, err)
			assert.Equal(t, "変更対象は見つかりませんでした。\n", report)
		})

		t.Run("書き換える行が無ければ、足さずに元のまま残す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "env/.env", "DB_HOST=db\n")
			write(t, root, openapiFile, "paths:\n    title: 一覧\n")
			write(t, root, copilotFile, "本文\n## 下位\n")

			report, err := replace(root, metadata{appName: "a", openapiTitle: "b", copilotTitle: "c"}, false)
			require.NoError(t, err)
			assert.Equal(t, "変更対象は見つかりませんでした。\n", report)
			assert.Equal(t, "DB_HOST=db\n", read(t, root, "env/.env"))
			assert.Equal(t, "paths:\n    title: 一覧\n", read(t, root, openapiFile))
			assert.Equal(t, "本文\n## 下位\n", read(t, root, copilotFile))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, copilotFile)))
			require.NoError(t, os.Mkdir(filepath.Join(root, copilotFile), 0o750))

			_, err := replace(root, metadata{appName: "a", openapiTitle: "b", copilotTitle: "c"}, false)
			require.Error(t, err)
		})
	})
}

func Test_plan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象ごとに、探す行と書く行を決める", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "env/.env", "")

			edits, err := plan(root, metadata{appName: "a", openapiTitle: "b", copilotTitle: "c"})
			require.NoError(t, err)
			assert.Equal(t, []edit{
				{file: "env/.env", prefix: "APP_NAME=", line: "APP_NAME=a"},
				{file: openapiFile, prefix: "  title: ", line: "  title: b"},
				{file: copilotFile, prefix: "# ", line: "# c"},
			}, edits)
		})

		t.Run("このリポジトリに、対象が全部ある", func(t *testing.T) {
			t.Parallel()

			dir, err := os.Getwd()
			require.NoError(t, err)
			root, err := reporoot.From(dir)
			require.NoError(t, err)

			edits, err := plan(root, metadata{})
			require.NoError(t, err)
			assert.Greater(t, len(edits), 2)

			for _, e := range edits {
				assert.FileExists(t, filepath.Join(root, e.file))
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("env のディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := plan(t.TempDir(), metadata{})
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := plan(filepath.Join(t.TempDir(), "absent"), metadata{})
			require.Error(t, err)
		})
	})
}

func Test_isEnvFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("env の直下の .env で始まる名前を対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isEnvFile("env/.env"))
			assert.True(t, isEnvFile("env/.env.dast"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの名前と、ほかの場所を外す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isEnvFile("env/README.md"))
			assert.False(t, isEnvFile("env/sample.env"))
			assert.False(t, isEnvFile("env/nested/.env"))
			assert.False(t, isEnvFile(".env"))
		})
	})
}

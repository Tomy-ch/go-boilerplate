package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/validate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var readme = strings.Join([]string{
	"# old-api",
	"",
	"![Go Version](https://img.shields.io/github/go-mod/go-version/old-org/old-api)",
	"![License](https://img.shields.io/github/license/old-org/old-api)",
	"",
	"```bash",
	"git clone https://github.com/old-org/old-api.git",
	"cd old-api",
	"```",
	"",
}, "\n")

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
	for _, name := range readmes {
		write(t, root, name, readme)
	}

	write(t, root, openapiFile, "info:\n  termsOfService: https://github.com/old-org/old-api\n")
	write(t, root, sonarFile, "sonar.projectKey=old-org_old-api\n")

	return root
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全部の対象を書き換え、書き換えたファイルを出す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"Example-Org/example-api"}, &stdout, io.Discard))

			for _, name := range readmes {
				assert.True(t, strings.HasPrefix(read(t, root, name), "# example-api\n"), name)
				assert.Contains(t, stdout.String(), "- "+name+"\n")
			}

			assert.Equal(t, "info:\n  termsOfService: https://github.com/Example-Org/example-api\n", read(t, root, openapiFile))
			assert.Equal(t, "sonar.projectKey=Example-Org_example-api\n", read(t, root, sonarFile))
			assert.Contains(t, stdout.String(), "置換完了: ")
			assert.Contains(t, stdout.String(), "make gen-api")
		})

		t.Run("--dry-run では書かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"org/api", "--dry-run"}, &stdout, io.Discard))
			assert.Equal(t, readme, read(t, root, "README.md"))
			assert.Contains(t, read(t, root, openapiFile), "old-org/old-api")
			assert.Contains(t, read(t, root, sonarFile), "old-org_old-api")
			assert.Contains(t, stdout.String(), "ドライラン: ")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("owner/repo の形でない値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"api"}, io.Discard, io.Discard), validate.ErrRepository)
		})

		t.Run("リポジトリ名が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), nil, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("対象を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "README.md")))
			require.NoError(t, os.Mkdir(filepath.Join(root, "README.md"), 0o750))

			require.Error(t, run(root, []string{"org/api"}, io.Discard, io.Discard))
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(newTree(t), []string{"org/api"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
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

			_, err := replace(root, "org/api", false)
			require.NoError(t, err)

			report, err := replace(root, "org/api", false)
			require.NoError(t, err)
			assert.Equal(t, "変更対象は見つかりませんでした。\n", report)
		})

		t.Run("SonarQube の設定が無くても、ほかを書き換える", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, sonarFile)))

			report, err := replace(root, "org/api", false)
			require.NoError(t, err)
			assert.Contains(t, report, "- "+openapiFile)
			assert.NotContains(t, report, sonarFile)
			assert.Contains(t, read(t, root, openapiFile), "org/api\n")
		})

		t.Run("README の全部の言語を対象に持つ", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"README.md",
				"README.ja.md", // doc-pair:line
			}, readmes)
		})

		t.Run("このリポジトリに、対象が全部ある", func(t *testing.T) {
			t.Parallel()

			dir, err := os.Getwd()
			require.NoError(t, err)
			root, err := reporoot.From(dir)
			require.NoError(t, err)

			for _, name := range append([]string{openapiFile}, readmes...) {
				assert.FileExists(t, filepath.Join(root, name))
			}

			// SonarQube を外すと、CI と設定が一緒に無くなる。
			if _, err := os.Stat(filepath.Join(root, ".github/workflows/sonarqube.yaml")); err == nil {
				assert.FileExists(t, filepath.Join(root, sonarFile))
			}
		})
	})
}

func Test_replaceReadme(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出し、バッジ、clone の URL、cd を書き換える", func(t *testing.T) {
			t.Parallel()

			want := strings.NewReplacer("old-org", "org", "old-api", "api").Replace(readme)

			assert.Equal(t, want, replaceReadme(readme, "org/api"))
		})

		t.Run("バッジと clone の URL は、出てくる全部を書き換える", func(t *testing.T) {
			t.Parallel()

			const content = "https://img.shields.io/github/license/a/b\nhttps://img.shields.io/github/license/c/d\n" +
				"https://github.com/a/b.git\nhttps://github.com/c/d.git\n"

			assert.Equal(t, "https://img.shields.io/github/license/org/api\nhttps://img.shields.io/github/license/org/api\n"+
				"https://github.com/org/api.git\nhttps://github.com/org/api.git\n", replaceReadme(content, "org/api"))
		})

		t.Run("置換の記号に見える名前をそのまま書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "# a$1b\nhttps://github.com/org/a$1b.git\n",
				replaceReadme("# old\nhttps://github.com/a/b.git\n", "org/a$1b"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つ目の見出しと cd、下位の見出しは変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "# api\n# 別の見出し\n## 下位\ncd api\ncd internal\n",
				replaceReadme("# old\n# 別の見出し\n## 下位\ncd old\ncd internal\n", "org/api"))
		})

		t.Run(".git で終わらないリンクは変えない", func(t *testing.T) {
			t.Parallel()

			const content = "See https://github.com/old-org/old-api/issues/1 for details.\n"

			assert.Equal(t, content, replaceReadme(content, "org/api"))
		})

		t.Run("Markdown のリンクの閉じ括弧を巻き込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "[badge](https://img.shields.io/github/license/org/api) 続き\n",
				replaceReadme("[badge](https://img.shields.io/github/license/a/b) 続き\n", "org/api"))
		})
	})
}

func Test_replaceTermsOfService(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("info の直下の URL を書き換える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "info:\n  termsOfService: https://github.com/org/api\n",
				replaceTermsOfService("info:\n  termsOfService: https://github.com/a/b\n", "org/api"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("字下げの違う行と、GitHub でない URL は変えない", func(t *testing.T) {
			t.Parallel()

			const content = "termsOfService: https://github.com/a/b\n  termsOfService: https://example.com/terms\n"

			assert.Equal(t, content, replaceTermsOfService(content, "org/api"))
		})
	})
}

func Test_replaceSonarProject(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーは owner_repo、組織は小文字の owner、表示名は repo にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "sonar.projectKey=Example-Org_api\nsonar.organization=example-org\nsonar.projectName=api\nsonar.sources=.\n",
				replaceSonarProject("sonar.projectKey=a_b\nsonar.organization=a\nsonar.projectName=b\nsonar.sources=.\n", "Example-Org/api"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "sonar.sources=.\n", replaceSonarProject("sonar.sources=.\n", "org/api"))
		})
	})
}

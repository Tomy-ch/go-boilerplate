package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/reporoot"
)

const (
	checksFile = ".github/settings/checks.json"
	// setupWorkflow は、初期設定を終えると消えるワークフロー。その後の木でも、このテストは走る。
	setupWorkflow = ".github/workflows/setup-scripts-check.yaml" //nolint:gosec // ファイルの名前で、秘密の値ではない
)

func repositoryRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

func readRepository(t *testing.T, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), filepath.FromSlash(rel)))
	require.NoError(t, err)

	return string(content)
}

// remainingReplacements は、docReplacements のうち、初期設定で消えたファイルへの宣言を除いて返す。
func remainingReplacements(t *testing.T) []replacement {
	t.Helper()

	_, err := os.Stat(filepath.Join(repositoryRoot(t), filepath.FromSlash(setupWorkflow)))
	if err == nil {
		return docReplacements()
	}

	require.ErrorIs(t, err, fs.ErrNotExist)

	return slices.DeleteFunc(docReplacements(), func(declared replacement) bool { return declared.file == setupWorkflow })
}

// repositoryContents は、宣言したファイルの、いまの本文を返す。
func repositoryContents(t *testing.T, declared []replacement) contents {
	t.Helper()

	source := contents{}
	for _, entry := range declared {
		source[entry.file] = readRepository(t, entry.file)
	}

	return source
}

func Test_forFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの宣言にも、ファイルと言語を付ける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []replacement{
				{file: "a.md", mode: english, from: "x"},
				{file: "a.md", mode: english, from: "y", to: "z"},
			}, forFile("a.md", english, drop("x"), swap("y", "z")))
		})
	})
}

func Test_drop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空への差し替えを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, change{from: "x"}, drop("x"))
		})
	})
}

func Test_swap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("差し替えを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, change{from: "x", to: "y"}, swap("x", "y"))
		})
	})
}

func Test_commitSubject(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("選択ごとに違う、Docs の題を返す", func(t *testing.T) {
			t.Parallel()

			subjects := map[string]bool{commitSubject(english): true, commitSubject(japanese): true, commitSubject(both): true}

			assert.Len(t, subjects, 3)

			for subject := range subjects {
				assert.True(t, strings.HasPrefix(subject, "Docs: "), subject)
			}
		})

		t.Run("知らない選択なら、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, commitSubject(anyLanguage))
			assert.Empty(t, commitSubject("fr"))
		})
	})
}

func Test_removedPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれも、いまのリポジトリに在る", func(t *testing.T) {
			t.Parallel()

			require.NotEmpty(t, removedPaths())

			for _, removed := range removedPaths() {
				_, err := os.Stat(filepath.Join(repositoryRoot(t), filepath.FromSlash(removed)))
				require.NoError(t, err)
			}
		})
	})
}

func Test_selfDestructPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("このツールと、検査と通信先の宣言を持つワークフローを返す", func(t *testing.T) {
			t.Parallel()

			const workflow = ".github/workflows/doc-language-removal-check.yaml"

			assert.Equal(t, []string{workflow, "scripts/setup/remove-doc-language"}, selfDestructPaths())
			assert.Contains(t, readRepository(t, ".github/egress.toml"), `[job."`+path.Base(workflow)+`:`)
			assert.Contains(t, readRepository(t, checksFile), `"workflow": "`+path.Base(workflow)+`"`)
		})
	})
}

func Test_allowedMentions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳の名前に似た行だけを挙げる", func(t *testing.T) {
			t.Parallel()

			require.NotEmpty(t, allowedMentions())

			for _, allowed := range allowedMentions() {
				assert.True(t, namesAnyTranslation(allowed), allowed)
			}
		})
	})
}

// documentLines は、dirs の下の Markdown に在る行を、前後の空白を除いて返します。
func documentLines(t *testing.T, dirs []string) map[string]bool {
	t.Helper()

	lines := map[string]bool{}

	for _, dir := range dirs {
		root := filepath.Join(repositoryRoot(t), filepath.FromSlash(dir))

		require.NoError(t, filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || filepath.Ext(name) != ".md" {
				return err
			}

			content, err := os.ReadFile(name) //nolint:gosec // 宣言したフォルダの中のファイル
			for line := range strings.SplitSeq(string(content), "\n") {
				lines[strings.TrimSpace(line)] = true
			}

			return err
		}))
	}

	return lines
}

func Test_declaredLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれも、対訳と一緒に消えるフォルダの文書に、行として在る", func(t *testing.T) {
			t.Parallel()

			lines := documentLines(t, removedPaths())

			require.NotEmpty(t, declaredLines())

			for _, declared := range declaredLines() {
				assert.True(t, lines[declared], declared)
			}
		})
	})
}

func Test_toolReplacements(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれも、いまの本文に当たる", func(t *testing.T) {
			t.Parallel()

			declared := toolReplacements()

			assert.NotEmpty(t, declared)
			assert.Empty(t, repositoryContents(t, declared).stale(declared))
		})
	})
}

func Test_docReplacements(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれも、いまの本文に当たる", func(t *testing.T) {
			t.Parallel()

			declared := remainingReplacements(t)

			assert.NotEmpty(t, declared)
			assert.Empty(t, repositoryContents(t, declared).stale(declared))
		})

		t.Run("日本語を選んだときだけ、ポータルの言語を日本語にする", func(t *testing.T) {
			t.Parallel()

			const manifest = "docs/portal/manifest.yaml"

			source := contents{manifest: "meta:\n  title: x\n"}
			rules := foldRules{replacements: docReplacements()}

			planned, err := planFold(japanese, source, rules)

			require.NoError(t, err)
			assert.Equal(t, []operation{{write: manifest, content: "meta:\n  language: ja\n  title: x\n"}}, planned.operations)

			planned, err = planFold(english, source, rules)

			require.NoError(t, err)
			assert.Empty(t, planned.operations)
		})

		t.Run("差し替えた後の文は、対訳に触れない", func(t *testing.T) {
			t.Parallel()

			for _, declared := range docReplacements() {
				assert.NotContains(t, declared.to, translationSuffix)
			}
		})

		t.Run("差し替えた後も、検査の宣言を JSON として読める", func(t *testing.T) {
			t.Parallel()

			resolved, err := contents{checksFile: readRepository(t, checksFile)}.resolve(docReplacements(), pairMarker)

			require.NoError(t, err)
			assert.NotContains(t, resolved[checksFile], translationSuffix)
			assert.True(t, json.Valid([]byte(resolved[checksFile])))
		})
	})
}

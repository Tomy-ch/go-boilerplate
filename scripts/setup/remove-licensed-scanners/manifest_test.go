package main

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/files"
)

// markdownLink は、行内のリンクの、見出しへの指定を除いた宛先を取り出す。
var markdownLink = regexp.MustCompile(`\]\(([^)#\s]+)`)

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

func workflowNames(target scanner) []string {
	var names []string

	for _, removed := range target.allPaths() {
		if path.Dir(removed) == ".github/workflows" {
			names = append(names, path.Base(removed))
		}
	}

	return names
}

func readDocuments(t *testing.T, declared []scanner) map[string]string {
	t.Helper()

	docs := map[string]string{}

	for _, target := range declared {
		require.NotEmpty(t, target.docEdits, target.label)

		for _, edit := range target.docEdits {
			docs[edit.file] = readRepository(t, edit.file)
		}
	}

	return docs
}

// applyDocEdits は、docs に、declared の宣言を、宣言した順ですべて当てた本文を返す。
func applyDocEdits(t *testing.T, docs map[string]string, declared []scanner) map[string]string {
	t.Helper()

	applied := maps.Clone(docs)

	for _, target := range declared {
		for _, edit := range target.docEdits {
			content, err := edit.apply(applied[edit.file])
			require.NoError(t, err)

			applied[edit.file] = content
		}
	}

	return applied
}

// brokenLinks は、Markdown の本文 content が持つリンクのうち、gone とその下を指すものを返す。
func brokenLinks(file, content string, gone []string) []string {
	var broken []string

	for _, match := range markdownLink.FindAllStringSubmatch(content, -1) {
		linked := path.Join(path.Dir(file), match[1])

		if slices.ContainsFunc(gone, func(removed string) bool {
			return linked == removed || strings.HasPrefix(linked, removed+"/")
		}) {
			broken = append(broken, file+": "+linked)
		}
	}

	return broken
}

// assertWorkflowEdits は、workflowEdits の行が、残るワークフローにちょうど 1 か所在ることを確かめ、行の数を返す。
func assertWorkflowEdits(t *testing.T, declaredScanners []scanner) int {
	t.Helper()

	var declaredEdits []edits
	for _, target := range declaredScanners {
		declaredEdits = append(declaredEdits, target.workflowEdits...)
	}

	count := 0

	for _, declared := range declaredEdits {
		content := readRepository(t, declared.file)

		for _, block := range declared.blocks {
			assert.Equal(t, 1, strings.Count(content, block), block)
		}

		count += len(declared.blocks)
	}

	return count
}

// assertPaths は、道具も含めて消すパスがすべて在り、その中のワークフローが、検査と通信先の宣言を持つことを確かめる。
func assertPaths(t *testing.T, declared []scanner) {
	t.Helper()

	root := repositoryRoot(t)
	egress := readRepository(t, ".github/egress.toml")
	checks := readRepository(t, ".github/settings/checks.json")

	for _, target := range declared {
		for _, removed := range target.allPaths() {
			_, err := os.Stat(filepath.Join(root, filepath.FromSlash(removed)))
			require.NoError(t, err)
		}

		workflows := workflowNames(target)
		require.NotEmpty(t, workflows, target.label)

		for _, name := range workflows {
			assert.Contains(t, egress, `[job."`+name+`:`)
			assert.Contains(t, checks, `"workflow": "`+name+`"`)
		}
	}
}

func assertPinKeys(t *testing.T, declared []scanner) {
	t.Helper()

	lockfile := readRepository(t, pinFile)

	for _, target := range declared {
		require.NotEmpty(t, target.pinKeys, target.label)

		for _, key := range target.pinKeys {
			assert.Contains(t, lockfile, `"`+key+`"`)
		}
	}
}

// assertAlreadyRemoved は、どの製品の宣言も、本文 docs を撤去済みとみなしてそのまま返すことを確かめる。
func assertAlreadyRemoved(t *testing.T, docs map[string]string, declared []scanner) {
	t.Helper()

	for _, target := range declared {
		result, err := withoutDeclared(docs, target.docEdits)

		require.NoError(t, err, target.label)
		assert.Equal(t, docs, result, target.label)
	}
}

// assertNoBrokenLinks は、declared をすべて撤去した後の Markdown に、消えたパスへのリンクが無いことを確かめる。
func assertNoBrokenLinks(t *testing.T, declared []scanner) {
	t.Helper()

	var gone []string
	for _, target := range declared {
		gone = append(gone, target.allPaths()...)
	}

	removed := applyDocEdits(t, readDocuments(t, declared), declared)
	skipped := []string{".git", "node_modules", "vendor", "tmp"}

	documents, err := files.List(repositoryRoot(t), func(rel string) bool {
		return slices.Contains(skipped, path.Base(rel))
	}, func(rel string) bool { return path.Ext(rel) == ".md" })

	require.NoError(t, err)
	require.NotEmpty(t, documents)

	for _, document := range documents {
		content, edited := removed[document]
		if !edited {
			content = readRepository(t, document)
		}

		assert.Empty(t, brokenLinks(document, content, gone))
	}
}

func Test_scanners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書の宣言が、いまの文書にすべて当たる", func(t *testing.T) {
			t.Parallel()

			docs := readDocuments(t, scanners())

			assert.NotEqual(t, docs, applyDocEdits(t, docs, scanners()))
		})

		t.Run("すべて撤去した文書は、どの製品の宣言からも撤去済みに見える", func(t *testing.T) {
			t.Parallel()

			removed := applyDocEdits(t, readDocuments(t, scanners()), scanners())

			assertAlreadyRemoved(t, removed, scanners())
		})

		t.Run("撤去した後の文書に、消したパスへのリンクが無い", func(t *testing.T) {
			t.Parallel()

			assertNoBrokenLinks(t, scanners())
		})

		t.Run("残るワークフローから取り除く行が、ちょうど 1 か所に在る", func(t *testing.T) {
			t.Parallel()

			assert.Positive(t, assertWorkflowEdits(t, scanners()))
		})

		t.Run("宣言した pin のキーが lockfile に在る", func(t *testing.T) {
			t.Parallel()

			assertPinKeys(t, scanners())
		})

		t.Run("撤去するパスが在り、ワークフローは検査と通信先の宣言を持つ", func(t *testing.T) {
			t.Parallel()

			assertPaths(t, scanners())
		})

		t.Run("どの製品も、撤去済みかを見分けるパスを持つ", func(t *testing.T) {
			t.Parallel()

			for _, target := range scanners() {
				assert.NotEmpty(t, target.paths, target.label)
			}
		})

		t.Run("コミットの題が、決められた種類で始まる", func(t *testing.T) {
			t.Parallel()

			subject := regexp.MustCompile(`^(Feat|Fix|Refactor|Perf|Docs|Test|Build|CI|Chore|Style|Revert): .+`)

			assert.Regexp(t, subject, docsCommitSubject)

			for _, target := range scanners() {
				assert.Regexp(t, subject, target.commitSubject)
			}
		})

		t.Run("CI での実行を制限しないライセンスの Bearer は、対象に含めない", func(t *testing.T) {
			t.Parallel()

			for _, target := range scanners() {
				assert.NotContains(t, target.allPaths(), ".github/workflows/bearer.yaml")
			}
		})

		t.Run("SonarQube Cloud、CodeQL の順に撤去する", func(t *testing.T) {
			t.Parallel()

			declared := scanners()

			require.Len(t, declared, 2)
			assert.Equal(t, "SonarQube Cloud", declared[0].label)
			assert.Equal(t, "CodeQL", declared[1].label)
		})

		t.Run("最後の製品が、この道具と検証のワークフローも、撤去済みかの判断に使わずに消す", func(t *testing.T) {
			t.Parallel()

			declared := scanners()

			assert.Empty(t, declared[0].toolPaths)
			assert.Equal(t, []string{
				".github/workflows/licensed-scanners-removal-check.yaml",
				"scripts/setup/remove-licensed-scanners",
			}, declared[1].toolPaths)
		})

		t.Run("この道具を呼ぶ make の定義は、製品のコミットで消す", func(t *testing.T) {
			t.Parallel()

			declared := scanners()[1].workflowEdits
			edited := make([]string, 0, len(declared))

			for _, entry := range declared {
				edited = append(edited, entry.file)
			}

			assert.Subset(t, edited, []string{".gitignore", setupMake, setupTools})
		})
	})
}

func Test_scanner_transformer(t *testing.T) {
	t.Parallel()

	target := scanner{paths: []string{"a", "b"}}
	declared := edits{file: "a.md", blocks: []string{"行\n"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品のファイルが一部だけなら、行が消してあっても通す", func(t *testing.T) {
			t.Parallel()

			result, err := target.transformer(1)(declared, "残る\n")

			require.NoError(t, err)
			assert.Equal(t, "残る\n", result)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品のファイルがそろっていれば、行が無いと失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := target.transformer(2)(declared, "残る\n")

			require.ErrorIs(t, err, errMissingDeclaration)
		})
	})
}

func Test_scanner_allPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品のファイル、道具の順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b"}, scanner{paths: []string{"a"}, toolPaths: []string{"b"}}.allPaths())
		})
	})
}

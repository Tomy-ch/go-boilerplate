package main

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/reporoot"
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

// workflowNames は、target が撤去するワークフローのファイル名を返す。
func workflowNames(target scanner) []string {
	var names []string

	for _, removed := range target.paths {
		if path.Dir(removed) == ".github/workflows" {
			names = append(names, path.Base(removed))
		}
	}

	return names
}

// assertDocEdits は、docEdits が、いまの文書に、宣言した順ですべて当たることを確かめる。
func assertDocEdits(t *testing.T, declared []scanner) {
	t.Helper()

	byFile := map[string][]edits{}

	for _, target := range declared {
		require.NotEmpty(t, target.docEdits, target.label)

		for _, edit := range target.docEdits {
			byFile[edit.file] = append(byFile[edit.file], edit)
		}
	}

	for file, edits := range byFile {
		_, err := applyAll(readRepository(t, file), edits)
		require.NoError(t, err)
	}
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

// assertPaths は、paths がすべて在り、その中のワークフローが、検査と通信先の宣言を持つことを確かめる。
func assertPaths(t *testing.T, target scanner) {
	t.Helper()

	root := repositoryRoot(t)
	for _, removed := range target.paths {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(removed)))
		require.NoError(t, err)
	}

	workflows := workflowNames(target)
	require.NotEmpty(t, workflows, target.label)

	egress := readRepository(t, ".github/egress.toml")
	checks := readRepository(t, ".github/settings/checks.json")

	for _, name := range workflows {
		assert.Contains(t, egress, `[job."`+name+`:`)
		assert.Contains(t, checks, `"workflow": "`+name+`"`)
	}
}

func assertPinKeys(t *testing.T, target scanner) {
	t.Helper()

	lockfile := readRepository(t, pinFile)

	require.NotEmpty(t, target.pinKeys, target.label)

	for _, key := range target.pinKeys {
		assert.Contains(t, lockfile, `"`+key+`"`)
	}
}

func Test_scanners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書の宣言が、いまの文書にすべて当たる", func(t *testing.T) {
			t.Parallel()

			assertDocEdits(t, scanners())
		})

		t.Run("残るワークフローから取り除く行が、ちょうど 1 か所に在る", func(t *testing.T) {
			t.Parallel()

			assert.Positive(t, assertWorkflowEdits(t, scanners()))
		})

		t.Run("宣言した pin のキーが lockfile に在る", func(t *testing.T) {
			t.Parallel()

			for _, target := range scanners() {
				assertPinKeys(t, target)
			}
		})

		t.Run("撤去するパスが在り、ワークフローは検査と通信先の宣言を持つ", func(t *testing.T) {
			t.Parallel()

			for _, target := range scanners() {
				assertPaths(t, target)
			}
		})

		t.Run("撤去済みかを見分けるパスは、撤去の対象に含まれる", func(t *testing.T) {
			t.Parallel()

			for _, target := range scanners() {
				assert.Contains(t, target.paths, target.presenceMarker)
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
				assert.NotContains(t, target.paths, ".github/workflows/bearer.yaml")
			}
		})

		t.Run("SonarQube Cloud、CodeQL の順に撤去する", func(t *testing.T) {
			t.Parallel()

			declared := scanners()

			require.Len(t, declared, 2)
			assert.Equal(t, "SonarQube Cloud", declared[0].label)
			assert.Equal(t, ".github/workflows/code-ql.yaml", declared[1].presenceMarker)
		})

		t.Run("最後の製品が、この道具と検証のワークフローも消す", func(t *testing.T) {
			t.Parallel()

			declared := scanners()

			assert.Subset(t, declared[len(declared)-1].paths, []string{
				".github/workflows/licensed-scanners-removal-check.yaml",
				"scripts/setup/remove-licensed-scanners",
			})
			assert.Contains(t, declared[len(declared)-1].workflowEdits,
				edits{file: ".gitignore", blocks: []string{"/remove-licensed-scanners\n"}})
		})
	})
}

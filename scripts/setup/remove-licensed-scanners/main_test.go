package main

import (
	"bytes"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
)

const (
	alphaWorkflow = ".github/workflows/alpha.yaml"
	betaWorkflow  = ".github/workflows/beta.yaml"
	keptWorkflow  = ".github/workflows/kept.yaml"
	guide         = "docs/guide.md"
	toolFile      = "tools/remover.txt"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // テストが組み立てた引数
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })

	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))

	return strings.TrimSpace(string(output))
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // テストが作った一時フォルダの中
	require.NoError(t, err)

	return string(content)
}

func subjects(t *testing.T, root string) []string {
	t.Helper()

	return strings.Split(git(t, root, "log", "--reverse", "--format=%s"), "\n")
}

// newRepository は、alpha と beta の 2 製品と、残るワークフローを持つリポジトリを作る。
func newRepository(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, alphaWorkflow, "steps:\n  - uses: owner/alpha@aaa # v1\n  - uses: shared/tool/sub@bbb # v2\n")
	write(t, root, betaWorkflow, "steps:\n  - uses: owner/beta@ccc # v3\n  - uses: pair/tool@ddd # v4\n")
	write(t, root, keptWorkflow, "watch:\n  - Alpha\n  - Beta\nsteps:\n  - uses: shared/tool@bbb # v2\n")
	write(t, root, "alpha.properties", "key=value\n")
	write(t, root, pinFile, "\"owner/alpha@v1\" = \"aaa\"\n\"shared/tool@v2\" = \"bbb\"\n\"owner/beta@v3\" = \"ccc\"\n\"pair/tool@v4\" = \"ddd\"\n")
	write(t, root, ".github/egress.toml", "[job.\"alpha.yaml:scan\"]\nallow = [\"a\"]\n\n[job.\"kept.yaml:run\"]\nallow = [\"k\"]\n")
	write(t, root, ".github/settings/checks.json", `{"checks": [{"workflow": "alpha.yaml"}, {"workflow": "kept.yaml"}]}`)
	write(t, root, guide, "# G\n\nalpha の行\n\nbeta の行\n\nscans: alpha, beta\n")
	write(t, root, toolFile, "道具\n")

	git(t, root, "init", "--quiet", "--initial-branch=main")
	git(t, root, "config", "user.name", "test")
	git(t, root, "config", "user.email", "test@example.com")
	git(t, root, "config", "commit.gpgsign", "false")
	git(t, root, "config", "core.hooksPath", filepath.Join(root, ".git", "hooks"))
	git(t, root, "add", "-A")
	git(t, root, "commit", "--quiet", "-m", "Chore: 初期化")

	return root
}

func products() []scanner {
	return []scanner{
		{
			label:         "Alpha",
			commitSubject: "CI: Alpha を撤去する",
			paths:         []string{alphaWorkflow, "alpha.properties"},
			pinKeys:       []string{"owner/alpha@v1", "shared/tool@v2"},
			workflowEdits: []edits{{file: keptWorkflow, blocks: []string{"  - Alpha\n"}}},
			docEdits:      []edits{{file: guide, blocks: []string{"alpha の行\n\n"}, fragments: []string{"alpha, "}}},
		},
		{
			label:         "Beta",
			commitSubject: "CI: Beta を撤去する",
			paths:         []string{betaWorkflow},
			toolPaths:     []string{toolFile},
			pinKeys:       []string{"owner/beta@v3", "pair/tool@v4"},
			workflowEdits: []edits{{file: keptWorkflow, blocks: []string{"  - Beta\n"}}},
			docEdits:      []edits{{file: guide, blocks: []string{"beta の行\n\n"}, fragments: []string{"scans: beta"}}},
		},
	}
}

const (
	sharedFile    = "scripts/setup/lib/files/files.go"
	setupToolFile = toolDir + "/main.go"
	otherToolFile = "scripts/setup/other-tool/main.go"
)

// newSetupRepository は、newRepository に、この道具と共有の部品と、extra のファイルを足したリポジトリを作る。
func newSetupRepository(t *testing.T, extra ...string) string {
	t.Helper()

	root := newRepository(t)
	for _, rel := range append([]string{"scripts/setup/README.md", setupToolFile, sharedFile}, extra...) {
		write(t, root, rel, "本文\n")
	}

	git(t, root, "add", "-A")
	git(t, root, "commit", "--quiet", "-m", "Chore: 道具を足す")

	return root
}

// setupProducts は、beta と一緒にこの道具を消す products を返す。
func setupProducts() []scanner {
	declared := products()
	declared[1].toolPaths = []string{toolDir}

	return declared
}

func newRemover(root string, dryRun bool) (*remover, *bytes.Buffer) {
	var output bytes.Buffer

	return &remover{root: root, dryRun: dryRun, out: log.New(&output, "", 0)}, &output
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下のフォルダから動かしても、リポジトリの直下を対象にする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			git(t, root, "init", "--quiet")
			require.NoError(t, os.Mkdir(filepath.Join(root, "sub"), 0o750))

			var stdout, stderr bytes.Buffer

			require.NoError(t, run(t.Context(), filepath.Join(root, "sub"), []string{"--dry-run"}, &stdout, &stderr))
			assert.Equal(t,
				"\n▶ SonarQube Cloud\n  - 撤去済みのため変更はありません\n\n▶ CodeQL\n  - 撤去済みのため変更はありません\n"+
					"\n撤去する物はありませんでした。\n"+
					"SONAR_TOKEN を登録済みの場合は、併せて削除してください（スクリプトからは操作できません）。\n",
				stdout.String())
			assert.Empty(t, stderr.String())
		})

		t.Run("使い方を求められたら、撤去せずに終わる", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.NoError(t, run(t.Context(), t.TempDir(), []string{"--help"}, &stdout, &stderr))
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "-dry-run")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("余分な引数が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.ErrorIs(t, run(t.Context(), t.TempDir(), []string{"extra"}, &stdout, &stderr), cliargs.ErrCount)
		})

		t.Run("リポジトリの外では失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.ErrorContains(t, run(t.Context(), t.TempDir(), []string{"--dry-run"}, &stdout, &stderr), "リポジトリの根が見つかりません")
		})
	})
}

func Test_remover_removeAll(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品ごとに 1 つ、文書に 1 つのコミットを積む", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, output := newRemover(root, false)

			require.NoError(t, target.removeAll(t.Context(), products()))

			assert.Equal(t, []string{"Chore: 初期化", "CI: Alpha を撤去する", "CI: Beta を撤去する", docsCommitSubject}, subjects(t, root))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
			assert.NoFileExists(t, filepath.Join(root, "alpha.properties"))
			assert.NoFileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))
			assert.Equal(t, "watch:\nsteps:\n  - uses: shared/tool@bbb # v2\n", read(t, root, keptWorkflow))
			assert.Equal(t, "\"shared/tool@v2\" = \"bbb\"\n", read(t, root, pinFile))
			assert.Equal(t, "[job.\"kept.yaml:run\"]\nallow = [\"k\"]\n", read(t, root, ".github/egress.toml"))
			assert.NotContains(t, read(t, root, ".github/settings/checks.json"), "alpha.yaml")
			assert.Equal(t, "# G\n\n\n", read(t, root, guide))
			assert.Contains(t, output.String(), "\n撤去完了: ")
			assert.NotContains(t, output.String(), "ドライラン")
		})

		t.Run("dry-run では、本番と同じ変更を挙げて、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			dry, planned := newRemover(root, true)

			require.NoError(t, dry.removeAll(t.Context(), products()))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
			assert.Len(t, subjects(t, root), 1)

			actual, done := newRemover(root, false)

			require.NoError(t, actual.removeAll(t.Context(), products()))

			body, tail, found := strings.Cut(planned.String(), "\nドライラン: 書き込みもコミットもしていません。\n")
			require.True(t, found)
			assert.NotEmpty(t, tail)
			assert.True(t, strings.HasPrefix(done.String(), strings.ReplaceAll(body, "→ コミット予定", "→ コミットしました")), done.String())
		})

		t.Run("2 回目は、コミットを積まない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			first, _ := newRemover(root, false)
			require.NoError(t, first.removeAll(t.Context(), products()))

			second, output := newRemover(root, false)

			require.NoError(t, second.removeAll(t.Context(), products()))
			assert.Len(t, subjects(t, root), 4)
			assert.NotContains(t, output.String(), "▶ ドキュメント")
			assert.NotContains(t, output.String(), "撤去完了")
			assert.Contains(t, output.String(), "\n撤去する物はありませんでした。\n")
		})

		t.Run("製品のコミットだけを戻しても、文書に触れずに撤去し直す", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			first, _ := newRemover(root, false)
			require.NoError(t, first.removeAll(t.Context(), products()))

			removed := git(t, root, "rev-parse", "HEAD^{tree}")

			git(t, root, "revert", "--no-edit", "HEAD~1")
			require.FileExists(t, filepath.Join(root, filepath.FromSlash(betaWorkflow)))
			require.FileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))

			second, output := newRemover(root, false)

			require.NoError(t, second.removeAll(t.Context(), products()))
			assert.Equal(t, removed, git(t, root, "rev-parse", "HEAD^{tree}"))
			assert.Equal(t, "CI: Beta を撤去する", git(t, root, "log", "-1", "--format=%s"))
			assert.Contains(t, output.String(), "▶ ドキュメント\n  - 撤去済みのため変更はありません\n")
			assert.Contains(t, output.String(), "\n撤去完了: ")
		})

		t.Run("ワークフローだけを先に消した木では、残りを撤去する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			git(t, root, "rm", "--quiet", alphaWorkflow)
			git(t, root, "commit", "--quiet", "-m", "CI: 手で消す")

			target, output := newRemover(root, false)

			require.NoError(t, target.removeAll(t.Context(), products()))
			assert.NoFileExists(t, filepath.Join(root, "alpha.properties"))
			assert.Equal(t, "# G\n\n\n", read(t, root, guide))
			assert.Len(t, subjects(t, root), 5)
			assert.Contains(t, output.String(), "\n撤去完了: ")
		})

		t.Run("製品のフォルダが空になって残っていても、ほかの残りを撤去する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.MkdirAll(filepath.Join(root, "alpha-config"), 0o750))

			declared := products()
			declared[0].paths = append(declared[0].paths, "alpha-config")

			target, output := newRemover(root, false)

			require.NoError(t, target.removeAll(t.Context(), declared))
			assert.Len(t, subjects(t, root), 4)
			assert.Contains(t, output.String(), "\n撤去完了: ")
		})

		t.Run("製品のファイルが無ければ、道具が残っていても何もしない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			git(t, root, "rm", "--quiet", alphaWorkflow, "alpha.properties", betaWorkflow)
			git(t, root, "commit", "--quiet", "-m", "CI: 手で消す")

			target, output := newRemover(root, false)

			require.NoError(t, target.removeAll(t.Context(), products()))
			assert.Len(t, subjects(t, root), 2)
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))
			assert.Contains(t, output.String(), "\n撤去する物はありませんでした。\n")
			assert.NotContains(t, output.String(), "撤去完了")
		})

		t.Run("先に 1 つを撤去してあれば、残りの製品だけを撤去する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			first, _ := newRemover(root, false)
			require.NoError(t, first.removeAll(t.Context(), products()[:1]))

			second, output := newRemover(root, false)

			require.NoError(t, second.removeAll(t.Context(), products()))
			assert.Contains(t, output.String(), "▶ Alpha\n  - 撤去済みのため変更はありません\n")
			assert.Equal(t, "CI: Beta を撤去する", subjects(t, root)[3])
		})

		t.Run("ほかの道具が残っていれば、共有の部品を消さない", func(t *testing.T) {
			t.Parallel()

			root := newSetupRepository(t, otherToolFile)
			target, output := newRemover(root, false)

			require.NoError(t, target.removeAll(t.Context(), setupProducts()))
			assert.NoDirExists(t, filepath.Join(root, filepath.FromSlash(toolDir)))
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(sharedFile)))
			assert.NotContains(t, output.String(), "scripts/setup/lib")
		})

		t.Run("ほかの道具が先に消えていれば、共有の部品も道具と同じコミットで消す", func(t *testing.T) {
			t.Parallel()

			root := newSetupRepository(t, otherToolFile)
			git(t, root, "rm", "--quiet", otherToolFile)
			git(t, root, "commit", "--quiet", "-m", "Chore: ほかの道具を消す")

			target, _ := newRemover(root, false)

			require.NoError(t, target.removeAll(t.Context(), setupProducts()))
			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/lib"))
			assert.FileExists(t, filepath.Join(root, "scripts/setup/README.md"))
			assert.Empty(t, git(t, root, "status", "--porcelain"))

			product := strings.Split(git(t, root, "show", "--format=%s", "--name-only", "HEAD~1"), "\n")
			assert.Equal(t, "CI: Beta を撤去する", product[0])
			assert.Subset(t, product, []string{setupToolFile, sharedFile})
		})

		t.Run("dry-run では、共有の部品を消す物に挙げて、消さない", func(t *testing.T) {
			t.Parallel()

			root := newSetupRepository(t)
			target, output := newRemover(root, true)

			require.NoError(t, target.removeAll(t.Context(), setupProducts()))
			assert.Contains(t, output.String(), "  - "+toolDir+"\n  - scripts/setup/lib\n")
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(sharedFile)))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未コミットの変更が在れば、始めない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, "new.txt", "")

			target, output := newRemover(root, false)

			var dirty *gitcommit.DirtyError

			require.ErrorAs(t, target.removeAll(t.Context(), products()), &dirty)
			assert.Empty(t, output.String())

			assert.FileExists(t, filepath.Join(root, "alpha.properties"))
		})

		t.Run("未コミットの変更が在れば、dry-run でも始めない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, "new.txt", "")

			target, output := newRemover(root, true)

			var dirty *gitcommit.DirtyError

			require.ErrorAs(t, target.removeAll(t.Context(), products()), &dirty)
			assert.Empty(t, output.String())

			assert.FileExists(t, filepath.Join(root, "alpha.properties"))
		})

		t.Run("後の製品の行が当たらなければ、前の製品も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, output := newRemover(root, false)
			declared := products()
			declared[1].workflowEdits[0].blocks = []string{"無い行\n"}

			require.ErrorIs(t, target.removeAll(t.Context(), declared), errMissingDeclaration)
			assert.Empty(t, output.String())
			assert.Len(t, subjects(t, root), 1)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("道具と一緒に消す製品だけが残る木でも、検査の宣言を読めなければ何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			first, _ := newRemover(root, false)
			require.NoError(t, first.removeAll(t.Context(), products()[:1]))

			write(t, root, ".github/settings/checks.json", "{")
			git(t, root, "commit", "--quiet", "-am", "CI: 壊す")

			head := git(t, root, "rev-parse", "HEAD")
			target, _ := newRemover(root, false)

			require.ErrorContains(t, target.removeAll(t.Context(), products()), ".github/settings/checks.json を書き換えられません")
			assert.Equal(t, head, git(t, root, "rev-parse", "HEAD"))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))
		})

		t.Run("製品の撤去に失敗したら、文書に進まない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, output := newRemover(root, false)
			declared := products()
			declared[1].toolPaths = []string{"../outside"}

			require.ErrorIs(t, target.removeAll(t.Context(), declared), files.ErrOutsideRoot)
			assert.NotContains(t, output.String(), "▶ ドキュメント")
			assert.Len(t, subjects(t, root), 2)
		})

		t.Run("文書の宣言が一部だけ本文に無ければ、何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, output := newRemover(root, false)
			declared := products()
			declared[1].docEdits[0].fragments = []string{"無い語句"}

			require.ErrorIs(t, target.removeAll(t.Context(), declared), errMissingDeclaration)
			assert.Empty(t, output.String())
			assert.Len(t, subjects(t, root), 1)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})
	})
}

func Test_remover_remove(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消したパス、宣言、残るワークフロー、pin の順に挙げる", func(t *testing.T) {
			t.Parallel()

			target, output := newRemover(newRepository(t), true)

			done, err := target.remove(t.Context(), products()[0])

			require.NoError(t, err)
			assert.True(t, done)
			assert.Equal(t, "\n▶ Alpha\n"+
				"  - lockfile の shared/tool@v2 は他から参照が残っているため保持しました\n"+
				"  - "+alphaWorkflow+"\n  - alpha.properties\n"+
				"  - .github/egress.toml\n  - .github/settings/checks.json\n  - "+keptWorkflow+"\n  - "+pinFile+"\n"+
				"  → コミット予定: CI: Alpha を撤去する\n", output.String())
		})

		t.Run("消したファイルの項目を基準値から除き、同じコミットに入れる", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, markerbaseline.File, `{"alpha.properties": 1, "docs/guide.md": 2}`)
			git(t, root, "add", "-A")
			git(t, root, "commit", "--quiet", "-m", "Chore: 基準値")

			target, _ := newRemover(root, false)

			done, err := target.remove(t.Context(), products()[0])

			require.NoError(t, err)
			assert.True(t, done)
			assert.JSONEq(t, `{"docs/guide.md": 2}`, read(t, root, markerbaseline.File))
			assert.Contains(t, strings.Split(git(t, root, "show", "--name-only", "--format="), "\n"), markerbaseline.File)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("先に消えていたファイルの項目は、基準値に残す", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(root, "alpha.properties")))
			write(t, root, markerbaseline.File, `{"alpha.properties": 1}`)

			target, _ := newRemover(root, false)

			_, err := target.remove(t.Context(), products()[0])

			require.NoError(t, err)
			assert.JSONEq(t, `{"alpha.properties": 1}`, read(t, root, markerbaseline.File))
		})

		t.Run("dry-run では、基準値を挙げて、書かない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, markerbaseline.File, `{"alpha.properties": 1}`)

			target, output := newRemover(root, true)

			_, err := target.remove(t.Context(), products()[0])

			require.NoError(t, err)
			assert.Contains(t, output.String(), "  - "+markerbaseline.File+"\n")
			assert.JSONEq(t, `{"alpha.properties": 1}`, read(t, root, markerbaseline.File))
		})

		t.Run("製品のファイルが 1 つも無ければ、撤去済みとみなす", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(betaWorkflow))))

			target, _ := newRemover(root, false)

			done, err := target.remove(t.Context(), products()[1])

			require.NoError(t, err)
			assert.False(t, done)
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))
			assert.Contains(t, read(t, root, keptWorkflow), "  - Beta\n")
		})

		t.Run("製品のファイルが一部だけ在れば、手で消してある宣言を飛ばして撤去する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(alphaWorkflow))))
			write(t, root, keptWorkflow, "watch:\n  - Beta\n")

			target, _ := newRemover(root, true)

			done, err := target.remove(t.Context(), products()[0])

			require.NoError(t, err)
			assert.True(t, done)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品のファイルの有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.remove(t.Context(), scanner{paths: []string{"alpha.properties/child"}})

			require.ErrorContains(t, err, "alpha.properties/child の有無を確かめられません")
		})

		t.Run("残るファイルへの宣言が当たらなければ、何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newRemover(root, false)
			declared := products()[0]
			declared.workflowEdits[0].blocks = []string{"無い行\n"}

			_, err := target.remove(t.Context(), declared)

			require.ErrorIs(t, err, errMissingDeclaration)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("基準値が壊れていれば、何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, markerbaseline.File, "[]")

			target, _ := newRemover(root, false)

			_, err := target.remove(t.Context(), products()[0])

			require.ErrorIs(t, err, markerbaseline.ErrShape)
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(alphaWorkflow)))
		})

		t.Run("基準値を開いて書けなければ、何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, markerbaseline.File, `{"alpha.properties": 1}`)
			require.NoError(t, os.Chmod(filepath.Join(root, filepath.FromSlash(markerbaseline.File)), 0o400))

			if os.Geteuid() == 0 {
				t.Skip("root は書き込みの権限に縛られないので、失敗を作れない")
			}

			target, _ := newRemover(root, false)

			_, err := target.remove(t.Context(), products()[0])

			require.ErrorIs(t, err, fs.ErrPermission)
			assert.FileExists(t, filepath.Join(root, filepath.FromSlash(alphaWorkflow)))
		})

		t.Run("リポジトリの外を指すパスは、消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.remove(t.Context(), scanner{paths: []string{alphaWorkflow, "../outside"}})

			require.ErrorIs(t, err, files.ErrOutsideRoot)
		})
	})
}

func Test_remover_gonePaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("この道具を消さない製品では、共有の部品を含めない", func(t *testing.T) {
			t.Parallel()

			root := newSetupRepository(t)
			target, _ := newRemover(root, false)

			got, err := target.gonePaths(setupProducts()[0])

			require.NoError(t, err)
			assert.Equal(t, []string{alphaWorkflow, "alpha.properties"}, got)
		})

		t.Run("ほかの道具が残っていれば、共有の部品を含めない", func(t *testing.T) {
			t.Parallel()

			root := newSetupRepository(t, otherToolFile)
			target, _ := newRemover(root, false)

			got, err := target.gonePaths(setupProducts()[1])

			require.NoError(t, err)
			assert.Equal(t, []string{betaWorkflow, toolDir}, got)
		})

		t.Run("残るのがこの道具とファイルだけなら、共有の部品を含める", func(t *testing.T) {
			t.Parallel()

			root := newSetupRepository(t)
			target, _ := newRemover(root, false)

			got, err := target.gonePaths(setupProducts()[1])

			require.NoError(t, err)
			assert.Equal(t, []string{betaWorkflow, toolDir, "scripts/setup/lib"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("道具の置き場を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(t.TempDir(), false)

			_, err := target.gonePaths(setupProducts()[1])

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "scripts/setup を読めません")
		})
	})
}

func Test_remover_countPresent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るファイルと、中身の在るフォルダだけを数える", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Mkdir(filepath.Join(root, "empty"), 0o750))

			target, _ := newRemover(root, false)

			count, err := target.countPresent([]string{alphaWorkflow, "docs", "absent.txt", "empty"})

			require.NoError(t, err)
			assert.Equal(t, 2, count)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.countPresent([]string{guide + "/child"})

			require.ErrorContains(t, err, "の有無を確かめられません")
		})
	})
}

func Test_remover_isEmptyDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが 1 つも無いフォルダだけを、空とみなす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "empty", "nested"), 0o750))
			write(t, root, "full/nested/a.txt", "")

			target, _ := newRemover(root, false)

			empty, err := target.isEmptyDir("empty")
			require.NoError(t, err)
			assert.True(t, empty)

			empty, err = target.isEmptyDir("full")
			require.NoError(t, err)
			assert.False(t, empty)

			empty, err = target.isEmptyDir("full/nested/a.txt")
			require.NoError(t, err)
			assert.False(t, empty)

			empty, err = target.isEmptyDir("absent")
			require.NoError(t, err)
			assert.False(t, empty)

			require.NoError(t, os.Mkdir(filepath.Join(root, "linked"), 0o750))
			require.NoError(t, os.Symlink("../empty", filepath.Join(root, "linked", "link")))

			empty, err = target.isEmptyDir("linked")
			require.NoError(t, err)
			assert.False(t, empty)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.isEmptyDir(guide + "/child")

			require.ErrorContains(t, err, "の有無を確かめられません")
		})
	})
}

func Test_remover_removable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空のフォルダだけを除き、リポジトリの外を指すものは残す", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Mkdir(filepath.Join(root, "empty"), 0o750))

			target, _ := newRemover(root, false)

			kept, err := target.removable([]string{alphaWorkflow, "empty", "../outside"})

			require.NoError(t, err)
			assert.Equal(t, []string{alphaWorkflow, "../outside"}, kept)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.removable([]string{guide + "/child"})

			require.ErrorContains(t, err, "の有無を確かめられません")
		})
	})
}

func Test_remover_applyEdits(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変わったファイルだけを返す", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newRemover(root, false)

			changed, err := target.applyEdits([]edits{
				{file: keptWorkflow, blocks: []string{"  - Alpha\n"}},
				{file: guide, blocks: []string{"無い行\n"}},
			}, edits.applyUnlessRemoved, false)

			require.NoError(t, err)
			assert.Equal(t, []string{keptWorkflow}, changed)
			assert.NotContains(t, read(t, root, keptWorkflow), "  - Alpha\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言を当てられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.applyEdits([]edits{{file: guide, blocks: []string{"無い行\n"}}}, edits.apply, false)

			require.ErrorIs(t, err, errMissingDeclaration)
		})
	})
}

func Test_remover_checkTargets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言がすべて当たれば、何も書かずに通す", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newRemover(root, false)

			require.NoError(t, target.checkTargets(products()))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("撤去済みの製品の宣言は見ない", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)
			declared := products()
			declared[1].paths = []string{"absent.yaml"}
			declared[1].docEdits[0].fragments = []string{"無い語句"}

			require.NoError(t, target.checkTargets(declared))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言が一部だけ本文に無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)
			declared := products()
			declared[1].docEdits[0].fragments = []string{"無い語句"}

			require.ErrorIs(t, target.checkTargets(declared), errMissingDeclaration)
		})

		t.Run("製品のファイルの有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			require.ErrorContains(t, target.checkTargets([]scanner{{paths: []string{guide + "/child"}}}), "の有無を確かめられません")
		})

		t.Run("道具の置き場を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			require.ErrorContains(t, target.checkTargets(setupProducts()), "scripts/setup を読めません")
		})
	})
}

func Test_remover_updateDocs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の製品を取り除いた後の本文に、次の製品の宣言を当てて書く", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newRemover(root, false)

			changed, err := target.updateDocs(products(), false)

			require.NoError(t, err)
			assert.Equal(t, []string{guide}, changed)
			assert.Equal(t, "# G\n\n\n", read(t, root, guide))
		})

		t.Run("記述がすべて消えていれば、変わった文書は無い", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, guide, "# G\n")

			target, _ := newRemover(root, false)

			changed, err := target.updateDocs(products(), false)

			require.NoError(t, err)
			assert.Empty(t, changed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言が一部だけ本文に無ければ、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newRemover(root, false)

			_, err := target.updateDocs(products()[1:], false)

			require.ErrorIs(t, err, errMissingDeclaration)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})
	})
}

func Test_remover_readDocs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在る文書だけを、宣言した順に 1 回ずつ返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "b.md", "b")
			write(t, root, "a.md", "a")

			target, _ := newRemover(root, false)

			order, docs, err := target.readDocs([]scanner{
				{docEdits: []edits{{file: "b.md"}, {file: "absent.md"}}},
				{docEdits: []edits{{file: "a.md"}, {file: "b.md"}}},
			})

			require.NoError(t, err)
			assert.Equal(t, []string{"b.md", "a.md"}, order)
			assert.Equal(t, map[string]string{"a.md": "a", "b.md": "b"}, docs)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない文書が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, _, err := target.readDocs([]scanner{{docEdits: []edits{{file: "docs"}}}})

			require.ErrorContains(t, err, "docs を読めません")
		})
	})
}

func Test_remover_prunedBaseline(t *testing.T) {
	t.Parallel()

	paths := []string{"alpha.properties", "tools/alpha"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消すパスとその下の項目だけを除き、名前が途中まで同じものと、ほかの食い違いは残す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "alpha.properties", "")
			write(t, root, "tools/alpha/a.go", "")
			write(t, root, "tools/alphabet.go", "")
			write(t, root, markerbaseline.File,
				`{"alpha.properties": 1, "tools/alpha/a.go": 2, "tools/alphabet.go": 3, "tools/alpha/gone.go": 4, "absent.md": 5}`)

			target, _ := newRemover(root, false)

			baseline, err := target.prunedBaseline(paths)

			require.NoError(t, err)
			assert.Equal(t, markerbaseline.Baseline{"tools/alphabet.go": 3, "tools/alpha/gone.go": 4, "absent.md": 5}, baseline)
		})

		t.Run("除いた後に項目が残らなくても、書き直すものとして返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "alpha.properties", "")
			write(t, root, markerbaseline.File, `{"alpha.properties": 1}`)

			target, _ := newRemover(root, false)

			baseline, err := target.prunedBaseline(paths)

			require.NoError(t, err)
			assert.Equal(t, markerbaseline.Baseline{}, baseline)
		})

		t.Run("基準値が無いか、除く項目が無ければ、何も返さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			target, _ := newRemover(root, false)

			baseline, err := target.prunedBaseline(paths)
			require.NoError(t, err)
			assert.Nil(t, baseline)

			write(t, root, markerbaseline.File, `{"kept.md": 1}`)

			baseline, err = target.prunedBaseline(paths)
			require.NoError(t, err)
			assert.Nil(t, baseline)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, markerbaseline.File, "[]")

			target, _ := newRemover(root, false)

			_, err := target.prunedBaseline(paths)

			require.ErrorIs(t, err, markerbaseline.ErrShape)
		})

		t.Run("項目のファイルの有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "tools/alpha", "")
			write(t, root, markerbaseline.File, `{"tools/alpha/a.go": 1}`)

			target, _ := newRemover(root, false)

			_, err := target.prunedBaseline(paths)

			require.ErrorContains(t, err, "tools/alpha/a.go の有無を確かめられません")
		})
	})
}

func Test_remover_checkEdits(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言がすべて当たれば、何も書かずに通す", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newRemover(root, false)

			require.NoError(t, target.checkEdits(products()[0], edits.apply))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言が当たらなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			require.ErrorIs(t,
				target.checkEdits(scanner{workflowEdits: []edits{{file: keptWorkflow, blocks: []string{"無い行\n"}}}}, edits.apply),
				errMissingDeclaration)
		})
	})
}

func Test_remover_checkPinFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書ける lockfile か、lockfile の無い木なら通す", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)
			require.NoError(t, target.checkPinFile())

			target, _ = newRemover(t.TempDir(), false)
			require.NoError(t, target.checkPinFile())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("lockfile の場所がフォルダなら失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(pinFile)), 0o750))

			target, _ := newRemover(root, false)

			require.Error(t, target.checkPinFile())
		})

		t.Run("書けない lockfile なら失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は書き込みの権限に縛られないので、失敗を作れない")
			}

			root := newRepository(t)
			require.NoError(t, os.Chmod(filepath.Join(root, filepath.FromSlash(pinFile)), 0o400))

			target, _ := newRemover(root, false)

			require.ErrorIs(t, target.checkPinFile(), fs.ErrPermission)
		})
	})
}

func Test_remover_writeBaseline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dry-run では書かない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, markerbaseline.File, `{"a.md": 1}`)

			target, _ := newRemover(root, true)

			require.NoError(t, target.writeBaseline(markerbaseline.Baseline{"b.md": 2}))
			assert.JSONEq(t, `{"a.md": 1}`, read(t, root, markerbaseline.File))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(t.TempDir(), false)

			require.ErrorContains(t, target.writeBaseline(markerbaseline.Baseline{}), "基準値を書き込めません")
		})
	})
}

func Test_remover_edit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("まだ残る製品だけが使う pin は残し、一緒に消す製品の分は数えない", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), true)

			changed, err := target.edit(scanner{pinKeys: []string{"owner/beta@v3"}}, edits.apply)

			require.NoError(t, err)
			assert.Empty(t, changed)

			target.gone = []string{betaWorkflow}

			changed, err = target.edit(scanner{pinKeys: []string{"owner/beta@v3"}}, edits.apply)

			require.NoError(t, err)
			assert.Equal(t, []string{pinFile}, changed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の宣言を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, ".github/settings/checks.json", "{")

			target, _ := newRemover(root, false)

			_, err := target.edit(products()[0], edits.apply)

			require.ErrorContains(t, err, ".github/settings/checks.json を書き換えられません")
		})

		t.Run("lockfile を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(pinFile))))
			require.NoError(t, os.Mkdir(filepath.Join(root, filepath.FromSlash(pinFile)), 0o750))

			target, _ := newRemover(root, false)

			_, err := target.edit(scanner{}, edits.apply)

			require.ErrorContains(t, err, pinFile+" を読めません")
		})

		t.Run("残るファイルを読めなければ、pin に触れずに失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に縛られないので、失敗を作れない")
			}

			root := newRepository(t)
			require.NoError(t, os.Chmod(filepath.Join(root, filepath.FromSlash(betaWorkflow)), 0))

			target, _ := newRemover(root, false)

			_, err := target.edit(scanner{pinKeys: []string{"owner/beta@v3"}}, edits.apply)

			require.ErrorContains(t, err, betaWorkflow+" を読めません")
			assert.Contains(t, read(t, root, pinFile), "owner/beta@v3")
		})
	})
}

func Test_remover_survivingContents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子のアクションを含め、撤去したパスを除いて返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, alphaWorkflow, "alpha")
			write(t, root, keptWorkflow, "kept")
			write(t, root, ".github/actions/a/b/action.yaml", "nested")

			target, _ := newRemover(root, true)
			target.gone = []string{alphaWorkflow}

			contents, err := target.survivingContents()

			require.NoError(t, err)
			assert.Equal(t, []string{"kept", "nested"}, contents)
		})

		t.Run("どちらのフォルダも無ければ、空を返す", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(t.TempDir(), true)

			contents, err := target.survivingContents()

			require.NoError(t, err)
			assert.Empty(t, contents)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フォルダの有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, ".github", "")

			target, _ := newRemover(root, true)

			_, err := target.survivingContents()

			require.ErrorContains(t, err, ".github/workflows の有無を確かめられません")
		})

		t.Run("フォルダを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に縛られないので、失敗を作れない")
			}

			root := t.TempDir()
			dir := filepath.Join(root, ".github", "workflows")
			require.NoError(t, os.MkdirAll(dir, 0o750))
			require.NoError(t, os.Chmod(dir, 0))
			t.Cleanup(func() { assert.NoError(t, os.Chmod(dir, 0o700)) }) //nolint:gosec // 一時フォルダを消せるように戻す

			target, _ := newRemover(root, true)

			_, err := target.survivingContents()

			require.ErrorContains(t, err, "ファイルを列挙できません")
		})
	})
}

func Test_remover_removeDocs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ文書への宣言を、製品の順に当てて 1 回だけ挙げる", func(t *testing.T) {
			t.Parallel()

			target, output := newRemover(newRepository(t), true)

			require.NoError(t, target.removeDocs(t.Context(), products()))
			assert.Equal(t, "\n▶ ドキュメント\n  - "+guide+"\n  → コミット予定: "+docsCommitSubject+"\n", output.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("撤去していない製品が先に要る宣言は失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), true)

			require.ErrorIs(t, target.removeDocs(t.Context(), products()[1:]), errMissingDeclaration)
		})
	})
}

func Test_remover_commit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変わったファイルが無ければ、コミットしたとは書かない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, output := newRemover(root, false)

			require.NoError(t, target.commit(t.Context(), nil, "CI: 空"))
			assert.Empty(t, output.String())
			assert.Len(t, subjects(t, root), 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コミットできなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, output := newRemover(newRepository(t), false)

			require.ErrorContains(t, target.commit(t.Context(), []string{"absent.txt"}, "CI: 失敗"), "git add に失敗しました")
			assert.NotContains(t, output.String(), "コミットしました")
		})
	})
}

func Test_remover_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るかどうかを返す", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			present, err := target.exists(guide)
			require.NoError(t, err)
			assert.True(t, present)

			present, err = target.exists("docs/absent.md")
			require.NoError(t, err)
			assert.False(t, present)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中がフォルダでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newRemover(newRepository(t), false)

			_, err := target.exists(guide + "/child")

			require.ErrorContains(t, err, "の有無を確かめられません")
		})
	})
}

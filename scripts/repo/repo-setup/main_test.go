package main

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// missingCommand は、PATH に存在しない実行ファイル名。失敗する手順を組み立てるために使います。
	missingCommand = "gobp-repo-setup-missing-command"
	// ghRepoViewCall は、リポジトリ名を引く output 呼び出しの記録表記。
	ghRepoViewCall = `gh repo view --json name,owner -q .owner.login + "/" + .name`
	// initialTagCall / initialTagPushCall は、初期タグを打つ 2 手順の記録表記。
	initialTagCall     = "git tag -a v0.0.0 -m Initial boilerplate tag"
	initialTagPushCall = "git push origin refs/tags/v0.0.0:refs/tags/v0.0.0"
	// branchPushCall は、用意したブランチをまとめて push する手順の記録表記。
	branchPushCall = "git push origin refs/heads/develop:refs/heads/develop refs/heads/staging:refs/heads/staging " +
		"refs/heads/production:refs/heads/production"
	pushURLCall    = "git remote get-url --push --all origin"
	pushURL        = "example-origin"
	getURLCall     = "git ls-remote --get-url -- "
	pushHostCall   = getURLCall + pushURL
	configCall     = "git config --null --list"
	hostCall       = "gh repo view --json url -q .url"
	gitHubURL      = "https://github.com/example-org/example-api\n"
	originRefsCall = "git ls-remote --refs example-origin refs/heads/* refs/tags/v0.0.0 refs/tags/v0.0.0/*"
)

// errFakeCommand は、差し替えた実行器が返す失敗。
var errFakeCommand = xerrors.New("fake command failed")

// fakeRunner は、git / gh を一切起動せず呼び出しの並びだけを控える実行器。
// bootstrap の手順はタグの一括削除と origin への push を含むため、
// 実リポジトリと GitHub へ触れずに骨格を検証する目的で実行層をここへ差し替えます。
type fakeRunner struct {
	// calls は、run / output が呼ばれた順の「実行ファイル 引数...」表記。
	calls []string
	// outputs は、output が返す標準出力（キーは calls と同じ表記）。
	outputs map[string]string
	// failOn は、この表記の呼び出しだけを失敗させます（空なら常に成功）。
	// allowFail は実行層の責務なのでここでは解釈しません。
	failOn string
	// branches は、branchExists が true を返すブランチ。
	branches map[string]bool
}

// runner は、この実行器を差し込んだ runner を返します。
func (f *fakeRunner) runner() runner {
	return runner{run: f.run, output: f.output, branchExists: f.branchExists}
}

func (f *fakeRunner) run(s step) error {
	call := s.String()
	f.calls = append(f.calls, call)

	if call == f.failOn {
		return errFakeCommand
	}

	return nil
}

func (f *fakeRunner) output(name string, args ...string) (string, error) {
	call := step{name: name, args: args}.String()
	f.calls = append(f.calls, call)

	if call == f.failOn {
		return "", errFakeCommand
	}

	if call == pushURLCall {
		return pushURL + "\n", nil
	}

	if destination, asked := strings.CutPrefix(call, getURLCall); asked && f.outputs[call] == "" {
		return destination + "\n", nil
	}

	return f.outputs[call], nil
}

func (f *fakeRunner) branchExists(branch string) bool { return f.branches[branch] }

// captureLog は、標準ロガーの出力先をバッファへ差し替え、その内容を読む関数を返します。
// 出力先はプロセス共通のため、使うテストは並列化できません。
func captureLog(t *testing.T) func() string {
	t.Helper()

	var buf bytes.Buffer

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	return buf.String
}

// commands は、手順を "実行ファイル 引数..." の文字列列へ畳みます。
func commands(steps []step) []string {
	got := make([]string, 0, len(steps))
	for _, s := range steps {
		got = append(got, s.String())
	}

	return got
}

// mkdirStep は、指定パスにディレクトリを作る手順を返します。手順が実行されたかを
// ファイルシステム側から観測するために使います。
func mkdirStep(path string) step {
	return step{name: "mkdir", args: []string{path}}
}

// git は、dir のリポジトリに対して git を実行します。作業中のリポジトリへ触れないよう、
// 対象は常に -C で明示します。
func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	//nolint:gosec // 引数はテスト内で組み立てた一時ディレクトリのパスと固定値
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

// initRepo は、コミットを 1 つ持つ独立した git リポジトリを一時ディレクトリに作り、そのパスを返します。
// リモートは持たせないため、誤って push 系の操作が走っても外へは出ません。
func initRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GH_REPO", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	dir := t.TempDir()

	git(t, dir, "init", "--quiet")
	git(t, dir, "config", "user.email", "repo-setup-test@example.com")
	git(t, dir, "config", "user.name", "repo-setup-test")
	git(t, dir, "config", "commit.gpgsign", "false")
	git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "initial")

	return dir
}

func addRemotes(t *testing.T, dir string, names ...string) {
	t.Helper()

	for _, name := range names {
		git(t, dir, "remote", "add", name, "https://example.com/"+name+"/example-api.git")
	}
}

func refsOf(t *testing.T, dir string) string {
	t.Helper()

	return gitOutput(t, dir, "for-each-ref", "--format=%(refname) %(objectname)")
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()

	//nolint:gosec // 引数はテスト内で組み立てた一時ディレクトリのパスと固定値
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).Output()
	require.NoError(t, err)

	return strings.TrimSpace(string(out))
}

// initRepoWithOrigin は、手元と origin のパスを返します。
// origin も一時ディレクトリに在るので、push は外へ出ません。
func initRepoWithOrigin(t *testing.T) (string, string) {
	t.Helper()

	dir, origin := initRepo(t), t.TempDir()
	git(t, origin, "init", "--quiet", "--bare")
	git(t, dir, "remote", "add", "origin", origin)
	git(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")

	return dir, origin
}

// unrelatedCommit は、dir の中に、HEAD と履歴のつながらないコミットを作ります。
func unrelatedCommit(t *testing.T, dir string) string {
	t.Helper()

	return gitOutput(t, dir, "commit-tree", "HEAD^{tree}", "-m", "unrelated root")
}

// readOnlyRunner は、output に渡された git だけを実際に行い、ほかの問い合わせには outputs で答える実行器を返します。
// 検査が抜けても、run に渡された、手元と origin と GitHub を変える手順は記録されるだけです。
func readOnlyRunner(f *fakeRunner) runner {
	r := f.runner()
	r.output = func(name string, args ...string) (string, error) {
		if name != "git" {
			answer, known := f.outputs[step{name: name, args: args}.String()]
			if !known {
				return "", errFakeCommand
			}

			return answer, nil
		}

		return output(name, args...)
	}

	return r
}

// startRebase は、dir が開いているブランチの rebase を、途中で止めた状態にします。
func startRebase(t *testing.T, dir string) {
	t.Helper()

	git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "top")
	t.Setenv("GIT_SEQUENCE_EDITOR", "echo break >")
	git(t, dir, "rebase", "--quiet", "--interactive", "HEAD~1")
	require.Empty(t, gitOutput(t, dir, "branch", "--show-current"))
}

func commitGate(t *testing.T, dir, content string) {
	t.Helper()

	name := filepath.Join(dir, filepath.FromSlash(gateFile))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
	git(t, dir, "add", gateFile)
	git(t, dir, "commit", "--quiet", "-m", "gate")
}

func Test_step_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行ファイル名と引数を空白でつないだ 1 行にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "git push origin :refs/tags/v1.0.0",
				step{name: "git", args: []string{"push", "origin", ":refs/tags/v1.0.0"}}.String())
		})

		t.Run("引数が無い場合は実行ファイル名に区切りの空白だけが続く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "gh ", step{name: "gh"}.String())
		})
	})
}

func Test_parseLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行と前後の空白を落として行を並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"v0.0.0", "v1.0.0"}, parseLines("v0.0.0\n\n  v1.0.0  \n"))
		})

		t.Run("出力が空なら空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, parseLines("\n \n"))
		})
	})
}

func Test_tagDeletionSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグごとにローカル削除とリモート削除を並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{
				"git tag -d v1.0.0",
				"git push origin :refs/tags/v1.0.0",
				"git tag -d v1.1.0",
				"git push origin :refs/tags/v1.1.0",
			}, commands(tagDeletionSteps([]string{"v1.0.0", "v1.1.0"})))
		})

		t.Run("リモート削除だけは失敗を許容する（ローカル限定のタグがあり得るため）", func(t *testing.T) {
			t.Parallel()
			steps := tagDeletionSteps([]string{"v1.0.0"})
			assert.False(t, steps[0].allowFail)
			assert.True(t, steps[1].allowFail)
		})

		t.Run("タグが無ければ手順も空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, tagDeletionSteps(nil))
		})
	})
}

func Test_initialTagSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注釈付きタグを作ってから push する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{
				"git tag -a v0.0.0 -m Initial boilerplate tag",
				initialTagPushCall,
			}, commands(initialTagSteps()))
		})

		t.Run("タグ作成は失敗を許容しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, initialTagSteps()[0].allowFail)
		})

		t.Run("初期タグの push は失敗を許容しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, initialTagSteps()[1].allowFail)
		})
	})
}

func Test_branchCreationSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既存ブランチが無ければ 3 本すべて作る", func(t *testing.T) {
			t.Parallel()
			steps, skipped := branchCreationSteps(nil)
			assert.Equal(t, []string{
				"git branch develop",
				"git branch staging",
				"git branch production",
			}, commands(steps))
			assert.Empty(t, skipped)
		})

		t.Run("既存ブランチは作らずスキップとして返す", func(t *testing.T) {
			t.Parallel()
			steps, skipped := branchCreationSteps([]string{"develop", "production"})
			assert.Equal(t, []string{"git branch staging"}, commands(steps))
			assert.Equal(t, []string{"develop", "production"}, skipped)
		})

		t.Run("すべて既存なら手順は空", func(t *testing.T) {
			t.Parallel()
			steps, skipped := branchCreationSteps([]string{"develop", "staging", "production"})
			assert.Empty(t, steps)
			assert.Len(t, skipped, 3)
		})
	})
}

func Test_branchPushStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既存かどうかに関わらず 3 本まとめて push する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, branchPushCall, branchPushStep().String())
		})
	})
}

func Test_fullRefspec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送る元と宛先に同じ完全な名前を置く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "refs/tags/v0.0.0:refs/tags/v0.0.0", fullRefspec("refs/tags/v0.0.0"))
		})
	})
}

func Test_defaultBranchStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("REST API でデフォルトブランチを production にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				"gh api --hostname github.com -X PATCH repos/example-org/example-api -f default_branch=production",
				defaultBranchStep("example-org/example-api").String())
		})
	})
}

func Test_isReleaseBranch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("release/ を含むブランチは破棄対象", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isReleaseBranch("release/v1.0.0"))
		})

		t.Run("前方一致ではなく部分一致で判定する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isReleaseBranch("hotfix/release/v1.0.0"))
		})

		t.Run("develop は破棄対象にしない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isReleaseBranch("develop"))
		})

		t.Run("production は破棄対象にしない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isReleaseBranch("production"))
		})

		t.Run("release で始まっても / が続かなければ破棄対象にしない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isReleaseBranch("feature/release-notes"))
		})

		t.Run("ブランチ名が空なら破棄対象にしない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isReleaseBranch(""))
		})
	})
}

func Test_originalBranchCleanupSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リリースブランチならローカルとリモートの両方を消す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{
				"git branch -D release/v1.0.0",
				"git push origin --delete release/v1.0.0",
			}, commands(originalBranchCleanupSteps("release/v1.0.0")))
		})

		t.Run("リモート削除だけは失敗を許容する（未 push のブランチがあり得るため）", func(t *testing.T) {
			t.Parallel()
			steps := originalBranchCleanupSteps("release/v1.0.0")
			assert.False(t, steps[0].allowFail)
			assert.True(t, steps[1].allowFail)
		})

		t.Run("リリースブランチでなければ何もしない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, originalBranchCleanupSteps("develop"))
		})

		t.Run("ブランチ名が空でも何もしない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, originalBranchCleanupSteps(""))
		})
	})
}

func Test_releaseNotesToDelete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期タグのノートだけを残す", func(t *testing.T) {
			t.Parallel()
			got := releaseNotesToDelete([]string{"v0.0.0.md", "v1.0.0.md", "v1.1.0.md"})
			assert.Equal(t, []string{"v1.0.0.md", "v1.1.0.md"}, got)
		})

		t.Run("初期タグのノートしか無ければ削除対象は空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, releaseNotesToDelete([]string{"v0.0.0.md"}))
		})

		t.Run("ディレクトリが空なら削除対象も空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, releaseNotesToDelete(nil))
		})
	})
}

func Test_tagExists(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("初期タグが存在すれば true", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "tag", initialTag)
			t.Chdir(dir)

			assert.True(t, tagExists(initialTag))
		})

		t.Run("固定のタグ名ではなく引数のタグを見て判定する", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "tag", "v1.2.3")
			t.Chdir(dir)

			assert.True(t, tagExists("v1.2.3"))
			assert.False(t, tagExists(initialTag))
		})

		t.Run("タグが存在しなければ false", func(t *testing.T) {
			t.Chdir(initRepo(t))

			assert.False(t, tagExists(initialTag))
		})

		t.Run("同名のブランチがあってもタグとしては存在しない", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "branch", "v0.0.0")
			t.Chdir(dir)

			assert.False(t, tagExists(initialTag))
		})

		t.Run("git リポジトリでなければ false", func(t *testing.T) {
			t.Chdir(t.TempDir())

			assert.False(t, tagExists(initialTag))
		})
	})
}

func Test_branchExists(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("ブランチが存在すれば true", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "branch", "develop")
			t.Chdir(dir)

			assert.True(t, branchExists("develop"))
		})

		t.Run("ブランチが存在しなければ false", func(t *testing.T) {
			t.Chdir(initRepo(t))

			assert.False(t, branchExists("develop"))
		})

		t.Run("同名のタグがあってもブランチとしては存在しない", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "tag", "develop")
			t.Chdir(dir)

			assert.False(t, branchExists("develop"))
		})

		t.Run("git リポジトリでなければ false", func(t *testing.T) {
			t.Chdir(t.TempDir())

			assert.False(t, branchExists("develop"))
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドが成功すればエラーを返さない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, run(step{name: "true"}))
		})

		t.Run("allowFail の手順は失敗してもエラーにしない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, run(step{name: missingCommand, allowFail: true}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("allowFail でない手順が失敗したらどの手順かを含むエラーを返す", func(t *testing.T) {
			t.Parallel()
			err := run(step{name: missingCommand, args: []string{"tag", "-d", "v1.0.0"}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed: "+missingCommand+" tag -d v1.0.0")
		})
	})
}

func Test_runner_runAll(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手順を並び順どおりにすべて実行する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			first := filepath.Join(dir, "first")
			second := filepath.Join(first, "second")

			require.NoError(t, hostRunner().runAll([]step{mkdirStep(first), mkdirStep(second)}))
			assert.DirExists(t, second)
		})

		t.Run("手順が無ければ何もせず成功する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, hostRunner().runAll(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した時点で後続の手順を実行しない", func(t *testing.T) {
			t.Parallel()
			never := filepath.Join(t.TempDir(), "never")

			err := hostRunner().runAll([]step{{name: missingCommand}, mkdirStep(never)})
			require.Error(t, err)
			assert.Contains(t, err.Error(), missingCommand)
			assert.NoDirExists(t, never)
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_hostRunner(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("run はホストのコマンドを実行する", func(t *testing.T) {
			require.NoError(t, hostRunner().run(step{name: "true"}))
		})

		t.Run("output はホストのコマンドの標準出力を返す", func(t *testing.T) {
			got, err := hostRunner().output("echo", "example-org/example-api")
			require.NoError(t, err)
			assert.Equal(t, "example-org/example-api\n", got)
		})

		t.Run("branchExists はホストの git でブランチの有無を見る", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "branch", "develop")
			t.Chdir(dir)

			assert.True(t, hostRunner().branchExists("develop"))
			assert.False(t, hostRunner().branchExists("staging"))
		})
	})
}

func Test_output(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を改行も落とさずそのまま返す", func(t *testing.T) {
			t.Parallel()
			got, err := output("echo", "example-org/example-api")
			require.NoError(t, err)
			assert.Equal(t, "example-org/example-api\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドが失敗したら出力は返さずどの実行かを含むエラーを返す", func(t *testing.T) {
			t.Parallel()
			got, err := output(missingCommand, "repo", "view")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed: "+missingCommand+" repo view")
			assert.Empty(t, got)
		})
	})
}

func Test_runPreflight(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("初期タグが無ければ初期化を許可する", func(t *testing.T) {
			t.Chdir(initRepo(t))

			require.NoError(t, runPreflight())
		})

		t.Run("ci-gate が検査を待つ形なら初期化を許可する", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			commitGate(t, dir, "run: go run ./scripts/workflow/pr-checks gate\n")

			require.NoError(t, runPreflight())
		})

		t.Run("手元の環境ブランチが HEAD と同じなら初期化を許可する", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop")

			require.NoError(t, runPreflight())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("初期タグが既にあれば初期化を止める", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "tag", initialTag)
			t.Chdir(dir)

			err := runPreflight()
			require.ErrorIs(t, err, errInitialTagExists)
		})

		t.Run("ci-gate が検査の結果を読まない設定のままなら初期化を止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			commitGate(t, dir, "env:\n  READ_RESULTS: \"false\"\n")

			require.ErrorIs(t, runPreflight(), errGateReadsNothing)
		})

		t.Run("直した ci-gate を commit していなければ初期化を止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			commitGate(t, dir, "env:\n  READ_RESULTS: \"false\"\n")
			require.NoError(t, os.WriteFile(gateFile, []byte("run: gate\n"), 0o600))

			require.ErrorIs(t, runPreflight(), errGateReadsNothing)
		})

		t.Run("commit を読めなければ初期化を止める", func(t *testing.T) {
			t.Chdir(t.TempDir())

			require.ErrorContains(t, runPreflight(), "git ls-tree")
		})

		t.Run("手元の環境ブランチが 1 本でも HEAD と違えば、その名前を出して初期化を止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop")
			commitGate(t, dir, "run: go run ./scripts/workflow/pr-checks gate\n")
			git(t, dir, "branch", "staging")

			err := runPreflight()
			require.ErrorIs(t, err, errBranchNotAtHead)
			assert.Contains(t, err.Error(), "【develop】")
		})

		t.Run("HEAD と違う環境ブランチが複数あれば、名前を全部出す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop")
			git(t, dir, "branch", defaultBranch)
			git(t, dir, "commit", "--allow-empty", "-m", "initialized")

			err := runPreflight()
			require.ErrorIs(t, err, errBranchNotAtHead)
			assert.Contains(t, err.Error(), "【develop, production】")
		})

		t.Run("手元のブランチが初期化を失敗させる状態なら、何も変えずに初期化を止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop/topic")

			before := refsOf(t, dir)

			require.ErrorIs(t, runPreflight(), errBranchNotCreatable)
			assert.Equal(t, before, refsOf(t, dir))
		})

		t.Run("gh が別のリポジトリを変える状態なら、何も変えずに初期化を止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin", "upstream")

			before := refsOf(t, dir)

			require.ErrorIs(t, runPreflight(), errOtherRemotes)
			assert.Equal(t, before, refsOf(t, dir))
		})
	})
}

func Test_inspectWorktree(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("commit していない変更が在るだけなら通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			commitGate(t, dir, "before\n")
			require.NoError(t, os.WriteFile(gateFile, []byte("after\n"), 0o600))

			require.NoError(t, inspectWorktree())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("リポジトリの外ならエラーを返す", func(t *testing.T) {
			t.Chdir(t.TempDir())

			require.ErrorContains(t, inspectWorktree(), "--absolute-git-dir")
		})

		t.Run("merge の途中なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			head := gitOutput(t, dir, "rev-parse", "HEAD")
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "MERGE_HEAD"), []byte(head+"\n"), 0o600))

			require.ErrorIs(t, inspectWorktree(), errOperationInProgress)
		})

		t.Run("rebase の途中なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			startRebase(t, dir)

			require.ErrorIs(t, inspectWorktree(), errOperationInProgress)
		})

		t.Run("操作の印が無くても、解決していない競合が在れば止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			commitGate(t, dir, "base\n")
			blob := gitOutput(t, dir, "rev-parse", "HEAD:"+gateFile)
			git(t, dir, "rm", "--quiet", "--cached", gateFile)

			cmd := exec.CommandContext(t.Context(), "git", "update-index", "--index-info")
			cmd.Stdin = strings.NewReader("100644 " + blob + " 2\t" + gateFile + "\n")
			require.NoError(t, cmd.Run())

			require.ErrorIs(t, inspectWorktree(), errOperationInProgress)
		})

		t.Run("タグを作る人の情報が決まらなければ止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_COMMITTER_EMAIL", "")
			require.NoError(t, os.Unsetenv("GIT_COMMITTER_EMAIL"))
			git(t, dir, "config", "--unset", "user.email")
			git(t, dir, "config", "user.useConfigOnly", "true")

			require.ErrorIs(t, inspectWorktree(), errNoCommitter)
		})
	})
}

func Test_inspectTarget(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("remote が origin だけで、gh の既定が決まっていなければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			require.NoError(t, inspectTarget())
		})

		t.Run("gh の既定が origin なら通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			require.NoError(t, inspectTarget())
		})

		t.Run("gh の既定が 2 回書かれ、後の値が origin なら通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			require.NoError(t, inspectTarget())
		})

		t.Run("remote が 1 つも無ければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			require.NoError(t, inspectTarget())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("GH_REPO が在れば、origin と同じリポジトリでも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			t.Setenv("GH_REPO", "origin/example-api")

			require.ErrorIs(t, inspectTarget(), errTargetOverridden)
		})

		t.Run("origin のほかに remote が在れば、gh の既定が origin でも、その名前を出して止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin", "upstream")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			err := inspectTarget()
			require.ErrorIs(t, err, errOtherRemotes)
			assert.Contains(t, err.Error(), "【upstream】")
		})

		t.Run("origin のほかの remote が複数在れば、名前を全部出す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "backup", "origin", "upstream")

			err := inspectTarget()
			require.ErrorIs(t, err, errOtherRemotes)
			assert.Contains(t, err.Error(), "【backup, upstream】")
		})

		t.Run("origin が無く、ほかの remote だけが在れば止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "backup")

			err := inspectTarget()
			require.ErrorIs(t, err, errOtherRemotes)
			assert.Contains(t, err.Error(), "【backup】")
		})

		t.Run("gh の既定が別のリポジトリの名前なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")

			require.ErrorIs(t, inspectTarget(), errTargetMarked)
		})

		t.Run("gh の既定が origin 自身の名前で書かれていても止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "origin/example-api")

			require.ErrorIs(t, inspectTarget(), errTargetMarked)
		})

		t.Run("gh の既定が 2 回書かれ、後の値が別のリポジトリの名前なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")

			require.ErrorIs(t, inspectTarget(), errTargetMarked)
		})

		t.Run("origin の読み取り先と push 先が違うリポジトリなら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/fork/example-api.git")

			require.ErrorIs(t, inspectTarget(), errOriginSplit)
		})

		t.Run("git リポジトリでなければ止まる", func(t *testing.T) {
			t.Setenv("GH_REPO", "")
			t.Chdir(t.TempDir())

			require.Error(t, inspectTarget())
		})
	})
}

func Test_inspectOriginURLs(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("push 先を別に決めていなければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			require.NoError(t, inspectOriginURLs())
		})

		t.Run("読み取りと push で接続の方式だけが違えば通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "git@example.com:origin/example-api.git")

			require.NoError(t, inspectOriginURLs())
		})

		t.Run("読み取りと push でホストの名前だけが違えば通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "git@work-alias:origin/example-api.git")

			require.NoError(t, inspectOriginURLs())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("push 先が別の所有者のリポジトリなら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/fork/example-api.git")

			require.ErrorIs(t, inspectOriginURLs(), errOriginSplit)
		})

		t.Run("push 先の 1 つだけが別のリポジトリでも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/origin/example-api.git")
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", "https://example.com/origin/mirror.git")

			require.ErrorIs(t, inspectOriginURLs(), errOriginSplit)
		})

		t.Run("origin が無ければ止まる", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			require.Error(t, inspectOriginURLs())
		})
	})
}

func Test_originURLs(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("何も指定しなければ、読み取り先を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/fork/example-api.git")

			got, err := originURLs()
			require.NoError(t, err)
			assert.Equal(t, "https://example.com/origin/example-api.git\n", got)
		})

		t.Run("push 先を指定すれば、push 先を全部返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/a/one.git")
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", "https://example.com/b/two.git")

			got, err := originURLs("--push", "--all")
			require.NoError(t, err)
			assert.Equal(t, "https://example.com/a/one.git\nhttps://example.com/b/two.git\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("origin が無ければ失敗する", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			_, err := originURLs()
			require.Error(t, err)
		})
	})
}

func Test_repositoryOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("https の URL から所有者と名前を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example-org/example-api", repositoryOf("https://example.com/example-org/example-api.git"))
		})

		t.Run("scp の形の URL から所有者と名前を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example-org/example-api", repositoryOf("git@example.com:example-org/example-api.git"))
		})

		t.Run("ポート付きの ssh の URL から所有者と名前を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example-org/example-api", repositoryOf("ssh://git@example.com:22/example-org/example-api.git"))
		})

		t.Run(".git と末尾の斜線の有無で変わらない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example-org/example-api", repositoryOf("https://example.com/example-org/example-api/"))
		})

		t.Run(".git の後に斜線が在っても取り除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example-org/example-api", repositoryOf("https://example.com/example-org/example-api.git/"))
		})

		t.Run("区切りが足りなければ、在る分だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example-api", repositoryOf("example-api"))
		})

		t.Run("空なら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, repositoryOf(""))
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_gitDirOf(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("同じ worktree なら、どこから指しても同じ場所を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			relative, err := gitDirOf(".")
			require.NoError(t, err)
			absolute, err := gitDirOf(dir)
			require.NoError(t, err)
			assert.Equal(t, relative, absolute)
			assert.Equal(t, ".git", filepath.Base(relative))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("無い場所ならエラーを返す", func(t *testing.T) {
			_, err := gitDirOf(filepath.Join(t.TempDir(), "missing"))
			require.ErrorContains(t, err, "--absolute-git-dir")
		})
	})
}

func Test_inspectLocalBranches(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("環境ブランチが 1 本も無ければ、作らずに通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			before := refsOf(t, dir)

			require.NoError(t, inspectLocalBranches())
			assert.Equal(t, before, refsOf(t, dir))
		})

		t.Run("別の worktree が production 以外の環境ブランチを開いていても通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "worktree", "add", "--quiet", "-b", "develop", filepath.Join(t.TempDir(), "other"))

			require.NoError(t, inspectLocalBranches())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("ブランチを読めなければエラーを返す", func(t *testing.T) {
			t.Chdir(t.TempDir())

			require.ErrorContains(t, inspectLocalBranches(), "git for-each-ref")
		})

		t.Run("HEAD と違う環境ブランチが在れば止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop")
			git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "initialized")

			require.ErrorIs(t, inspectLocalBranches(), errBranchNotAtHead)
		})

		t.Run("別の worktree が production を開いていれば、その場所を出して止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "worktree", "add", "--quiet", "-b", defaultBranch, filepath.Join(t.TempDir(), "other-tree"))

			err := inspectLocalBranches()
			require.ErrorIs(t, err, errBranchHeldElsewhere)
			assert.Contains(t, err.Error(), "other-tree")
		})

		t.Run("後で消す release ブランチを別の worktree も開いていれば止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "switch", "--quiet", "-c", "release/v1.0.0")
			git(t, dir, "worktree", "add", "--quiet", "--force", filepath.Join(t.TempDir(), "other-tree"), "release/v1.0.0")

			err := inspectLocalBranches()
			require.ErrorIs(t, err, errBranchHeldElsewhere)
			assert.Contains(t, err.Error(), "【release/v1.0.0】")
		})

		t.Run("最後の環境ブランチだけが作れない場合も止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", defaultBranch+"/topic")

			err := inspectLocalBranches()
			require.ErrorIs(t, err, errBranchNotCreatable)
			assert.Contains(t, err.Error(), "【production】")
		})
	})
}

func Test_otherWorktreeOf(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("いま居る worktree が開いているブランチなら空を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "switch", "--quiet", "-c", defaultBranch)

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("どの worktree も開いていなければ空を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", defaultBranch)

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("空白を含む場所も、途中で切らずに返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "worktree", "add", "--quiet", "-b", defaultBranch, filepath.Join(t.TempDir(), "other tree"))

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Equal(t, "other tree", filepath.Base(got))
		})

		t.Run("別の worktree がブランチを rebase の途中でも、その場所を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			other := filepath.Join(t.TempDir(), "rebasing")
			git(t, dir, "worktree", "add", "--quiet", "-b", defaultBranch, other)
			startRebase(t, other)

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Equal(t, "rebasing", filepath.Base(got))
		})

		t.Run("ディレクトリが消えた worktree でも、開いていた場所を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			other := filepath.Join(t.TempDir(), "removed")
			git(t, dir, "worktree", "add", "--quiet", "-b", defaultBranch, other)
			require.NoError(t, os.RemoveAll(other))

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Equal(t, "removed", filepath.Base(got))
		})

		t.Run("bare の HEAD が指していても、使っているとみなさない", func(t *testing.T) {
			_, origin := initRepoWithOrigin(t)
			git(t, origin, "branch", defaultBranch, "main")
			git(t, origin, "symbolic-ref", "HEAD", "refs/heads/"+defaultBranch)
			writeState(t, origin, "BISECT_START", defaultBranch+"\n")

			linked := filepath.Join(t.TempDir(), "linked")
			git(t, origin, "worktree", "add", "--quiet", linked, "main")
			t.Chdir(linked)

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("名前の途中までが同じブランチは見ない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "worktree", "add", "--quiet", "-b", defaultBranch+"/topic", filepath.Join(t.TempDir(), "other"))

			got, err := otherWorktreeOf(defaultBranch)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("リポジトリの外ならエラーを返す", func(t *testing.T) {
			t.Chdir(t.TempDir())

			_, err := otherWorktreeOf(defaultBranch)
			require.ErrorContains(t, err, "--absolute-git-dir")
		})
	})
}

func writeState(t *testing.T, gitDir, name, content string) {
	t.Helper()

	path := filepath.Join(gitDir, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func Test_operatesOn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("rebase の途中のブランチなら真を返す", func(t *testing.T) {
			t.Parallel()
			gitDir := t.TempDir()
			writeState(t, gitDir, "rebase-merge/head-name", "refs/heads/production\n")

			assert.True(t, operatesOn(gitDir, "production"))
			assert.False(t, operatesOn(gitDir, "develop"))
		})

		t.Run("パッチを当てる形の rebase の途中のブランチなら真を返す", func(t *testing.T) {
			t.Parallel()
			gitDir := t.TempDir()
			writeState(t, gitDir, "rebase-apply/head-name", "refs/heads/production\n")

			assert.True(t, operatesOn(gitDir, "production"))
			assert.False(t, operatesOn(gitDir, "develop"))
		})

		t.Run("bisect を始めたブランチなら真を返す", func(t *testing.T) {
			t.Parallel()
			gitDir := t.TempDir()
			writeState(t, gitDir, "BISECT_START", "production\n")

			assert.True(t, operatesOn(gitDir, "production"))
			assert.False(t, operatesOn(gitDir, "develop"))
		})

		t.Run("途中の操作が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, operatesOn(t.TempDir(), "production"))
		})
	})
}

func Test_tryCreateBranch(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("作れるブランチなら、作らずに通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			require.NoError(t, tryCreateBranch("develop"))
			assert.False(t, branchExists("develop"))
		})

		t.Run("参照のフックを走らせない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			hooks := t.TempDir()
			git(t, dir, "config", "core.hooksPath", hooks)

			hook, called := filepath.Join(hooks, "reference-transaction"), filepath.Join(t.TempDir(), "called")
			t.Setenv("HOOK_CALLED", called)
			//nolint:gosec // フックは実行できる必要がある
			require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\n: >\"$HOOK_CALLED\"\n"), 0o700))
			git(t, dir, "branch", "hooked")
			require.FileExists(t, called, "フックが動いていないと、切ったことを確かめられない")
			require.NoError(t, os.Remove(called))

			require.NoError(t, tryCreateBranch("develop"))
			assert.NoFileExists(t, called)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("名前がぶつかるブランチが在れば、両方の名前を出して失敗する", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop/topic")

			err := tryCreateBranch("develop")
			require.ErrorIs(t, err, errBranchNotCreatable)
			assert.Contains(t, err.Error(), "【develop】")
			assert.Contains(t, err.Error(), "refs/heads/develop/topic")
		})

		t.Run("参照のファイルが壊れていれば、その名前を出して失敗する", func(t *testing.T) {
			t.Setenv("GIT_DEFAULT_REF_FORMAT", "files")

			dir := initRepo(t)
			t.Chdir(dir)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "refs", "heads", "develop"), []byte("broken\n"), 0o600))

			err := tryCreateBranch("develop")
			require.ErrorIs(t, err, errBranchNotCreatable)
			assert.Contains(t, err.Error(), "refs/heads/develop")
		})
	})
}

func Test_branchesNotAtHead(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("手元に環境ブランチが無ければ空を返す", func(t *testing.T) {
			t.Chdir(initRepo(t))

			got, err := branchesNotAtHead()
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("HEAD より先に進んだブランチも返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "switch", "-c", "staging")
			git(t, dir, "commit", "--allow-empty", "-m", "ahead")
			git(t, dir, "switch", "--detach", "HEAD~1")

			got, err := branchesNotAtHead()
			require.NoError(t, err)
			assert.Equal(t, []string{"staging"}, got)
		})

		t.Run("名前の途中までが同じブランチは見ない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "branch", "develop/topic")
			git(t, dir, "commit", "--allow-empty", "-m", "initialized")

			got, err := branchesNotAtHead()
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("同名のタグとリモート追跡ブランチは見ない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "tag", "develop")
			git(t, dir, "update-ref", "refs/remotes/origin/production", "HEAD")
			git(t, dir, "commit", "--allow-empty", "-m", "initialized")

			got, err := branchesNotAtHead()
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("同名の古いタグがあってもブランチの先端で比べる", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "tag", "develop")
			git(t, dir, "commit", "--allow-empty", "-m", "initialized")
			git(t, dir, "branch", "develop")

			got, err := branchesNotAtHead()
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("ブランチを読めなければエラーを返す", func(t *testing.T) {
			t.Chdir(t.TempDir())

			_, err := branchesNotAtHead()
			require.ErrorContains(t, err, "git for-each-ref")
		})

		t.Run("HEAD がまだ無ければエラーを返す", func(t *testing.T) {
			dir := t.TempDir()
			git(t, dir, "init", "--quiet")
			t.Chdir(dir)

			_, err := branchesNotAtHead()
			require.ErrorContains(t, err, "HEAD^{commit}")
		})
	})
}

func Test_runBootstrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグの初期化・ブランチ作成・デフォルトブランチの移動をこの順で実行する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{
				ghRepoViewCall:              "example-org/example-api\n",
				"git branch --show-current": "develop\n",
			}}

			require.NoError(t, runBootstrap(f.runner()))

			tags := slices.Index(f.calls, "git tag")
			branches := slices.Index(f.calls, "git branch develop")
			moved := slices.Index(f.calls, ghRepoViewCall)
			require.NotEqual(t, -1, tags)
			require.NotEqual(t, -1, branches)
			require.NotEqual(t, -1, moved)
			assert.Less(t, tags, branches)
			assert.Less(t, branches, moved)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグの初期化に失敗したらブランチ作成へ進まない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: "git tag"}

			require.ErrorIs(t, runBootstrap(f.runner()), errFakeCommand)
			assert.NotContains(t, f.calls, "git branch develop")
		})

		t.Run("ブランチ作成に失敗したらデフォルトブランチを移動しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: branchPushCall}

			require.ErrorIs(t, runBootstrap(f.runner()), errFakeCommand)
			assert.NotContains(t, f.calls, ghRepoViewCall)
		})

		t.Run("デフォルトブランチの移動に失敗したらエラーを返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{ghRepoViewCall: "example-org/example-api\n"},
				failOn:  "gh api --hostname github.com -X PATCH repos/example-org/example-api -f default_branch=production",
			}

			require.ErrorIs(t, runBootstrap(f.runner()), errFakeCommand)
		})
	})
}

func Test_inspectViewedHost(t *testing.T) {
	t.Parallel()

	viewing := func(answer string) runner {
		return (&fakeRunner{outputs: map[string]string{hostCall: answer}}).runner()
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gh の見る origin が github.com なら、大文字と小文字を区別せずに通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectViewedHost(viewing(gitHubURL)))
			require.NoError(t, inspectViewedHost(viewing("https://GitHub.com/example-org/example-api\n")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gh の見る origin が別のホストなら止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectViewedHost(viewing("https://github.example.com/example-org/example-api\n")), errHostNotGitHub)
		})

		t.Run("名前の途中に github.com を含むだけのホストなら止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectViewedHost(viewing("https://github.com.example.com/example-org/example-api\n")), errHostNotGitHub)
		})

		t.Run("gh の答えにホストが無ければ止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectViewedHost(viewing("\n")), errHostNotGitHub)
		})

		t.Run("gh の答えが URL でなければ止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectViewedHost(viewing("https://[::1\n")), errHostUnreadable)
		})

		t.Run("gh が答えられなければ止める", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: hostCall}

			require.ErrorIs(t, inspectViewedHost(f.runner()), errHostUnreadable)
		})
	})
}

func Test_inspectOriginConfig(t *testing.T) {
	t.Parallel()

	inspect := func(settings string) error {
		return inspectOriginConfig((&fakeRunner{outputs: map[string]string{configCall: settings}}).runner())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URL と書き換えの設定が 1 行ずつなら通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspect("remote.origin.url\nhttps://github.com/example-org/example-api\x00"+
				"url.git@github.com:.insteadof\nhttps://github.com/\x00"))
		})

		t.Run("接続先に関わらない設定は、改行を含んでも、ほかの remote の設定でも通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspect("alias.both\n!first\nsecond\x00remote.upstream.vcs\nwork\x00core.bare\x00"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続を別のコマンドに任せる設定が在れば、値が何でも止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspect("remote.origin.vcs\nwork\x00"), errHostUnreadable)
			require.ErrorIs(t, inspect("remote.origin.vcs\n(none)\x00"), errHostUnreadable)
			require.ErrorIs(t, inspect("remote.origin.vcs\n\x00"), errHostUnreadable)
			require.ErrorIs(t, inspect("remote.origin.vcs\x00"), errHostUnreadable)
		})

		t.Run("読み取り先か push 先の URL に改行が在れば止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspect("remote.origin.url\n/srv/git/first\n/srv/git/second\x00"), errHostUnreadable)
			require.ErrorIs(t, inspect("remote.origin.pushurl\n/srv/git/first\n/srv/git/second\x00"), errHostUnreadable)
		})

		t.Run("書き換えの設定に制御文字が在れば止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspect("url.https://github.com/.insteadof\nwork:\nhome:\x00"), errHostUnreadable)
			require.ErrorIs(t, inspect("url.https://github.com/.pushinsteadof\nwork:\r\x00"), errHostUnreadable)
			require.ErrorIs(t, inspect("url.https://github.com/\t.insteadof\nwork:\x00"), errHostUnreadable)
		})

		t.Run("設定を読めなければ止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectOriginConfig((&fakeRunner{failOn: configCall}).runner()), errOriginUnreadable)
		})
	})
}

func Test_decidesDestination(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("origin の URL と、URL の書き換えの設定なら真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, decidesDestination("remote.origin.url"))
			assert.True(t, decidesDestination("remote.origin.pushurl"))
			assert.True(t, decidesDestination("url.https://github.com/.insteadof"))
			assert.True(t, decidesDestination("url.https://github.com/.pushinsteadof"))
		})

		t.Run("ほかの remote の URL と、接続先に関わらない設定なら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, decidesDestination("remote.upstream.url"))
			assert.False(t, decidesDestination("remote.origin.fetch"))
			assert.False(t, decidesDestination("alias.insteadof"))
		})
	})
}

func Test_inspectPushHosts(t *testing.T) {
	t.Parallel()

	pushing := func(destinations string) runner {
		f := &fakeRunner{outputs: map[string]string{
			"ssh -G -- git@work":                   "hostname github.com\n",
			"ssh -G -p 443 -- git@ssh.github.com":  "hostname ssh.github.com\n",
			"ssh -G -- git@enterprise":             "hostname github.example.com\n",
			"ssh -G -- enterprise-user@github.com": "hostname github.example.com\n",
		}}
		r := f.runner()
		r.output = func(name string, args ...string) (string, error) {
			if (step{name: name, args: args}).String() == pushURLCall {
				return destinations, nil
			}

			return f.output(name, args...)
		}

		return r
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("push 先が github.com なら、資格情報や大文字を含んでも通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectPushHosts(pushing("https://user@GitHub.com/example-org/example-api.git\n")))
		})

		t.Run("push 先が ssh の別名でも、指すホストが github.com なら通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectPushHosts(pushing("git@work:example-org/example-api.git\n")))
		})

		t.Run("443 番の ssh で GitHub につなぐ push 先なら通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectPushHosts(pushing("ssh://git@ssh.github.com:443/example-org/example-api.git\n")))
		})

		t.Run("手元のパスなら通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectPushHosts(pushing("/srv/git/example-api.git\n")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("push 先の 1 つだけが別のホストでも止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectPushHosts(pushing(gitHubURL+"https://github.example.com/example-org/example-api.git\n")), errHostNotGitHub)
		})

		t.Run("push 先の ssh の別名が別のホストを指していれば止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectPushHosts(pushing("git@enterprise:example-org/example-api.git\n")), errHostNotGitHub)
		})

		t.Run("ssh の設定が、ユーザー名によって別のホストを指していれば止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectPushHosts(pushing("enterprise-user@github.com:example-org/example-api.git\n")), errHostNotGitHub)
		})

		t.Run("ホストを確かめられない push 先なら止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectPushHosts(pushing("https::https://github.example.com/example-org/example-api.git\n")), errHostUnreadable)
		})

		t.Run("push 先の 1 つだけが空でも、宛先が無いものとして進めずに止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectPushHosts(pushing(" \n")), errHostUnreadable)
			require.ErrorIs(t, inspectPushHosts(pushing(gitHubURL+"\t\n")), errHostUnreadable)
		})

		t.Run("接続先を確かめられなくする設定が在れば、push 先を読む前に止める", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{outputs: map[string]string{configCall: "remote.origin.vcs\nwork\x00"}}

			require.ErrorIs(t, inspectPushHosts(f.runner()), errHostUnreadable)
			assert.Equal(t, []string{configCall}, f.calls)
		})

		t.Run("push 先を読めなければ止める", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: pushURLCall}

			require.ErrorIs(t, inspectPushHosts(f.runner()), errOriginUnreadable)
		})
	})
}

func Test_inspectPushHost(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("github.com への push 先なら通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectPushHost((&fakeRunner{}).runner(), "https://github.com/example-org/example-api.git"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のホストへの push 先なら止める", func(t *testing.T) {
			t.Parallel()

			err := inspectPushHost((&fakeRunner{}).runner(), "https://github.example.com/example-org/example-api.git")

			require.ErrorIs(t, err, errHostNotGitHub)
		})

		t.Run("空の push 先と、前後に空白の在る push 先なら止める", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectPushHost((&fakeRunner{}).runner(), ""), errHostUnreadable)
			require.ErrorIs(t, inspectPushHost((&fakeRunner{}).runner(), "/srv/git/example-api.git "), errHostUnreadable)
		})

		t.Run("書き換えの結果を読めなければ止める", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: pushHostCall}

			require.ErrorIs(t, inspectPushHost(f.runner(), pushURL), errOriginUnreadable)
		})
	})
}

func Test_hostOf(t *testing.T) {
	t.Parallel()

	r := (&fakeRunner{outputs: map[string]string{
		"ssh -G -- work":             "hostname github.com\n",
		"ssh -G -- git@work":         "hostname github.com\n",
		"ssh -G -p 2222 -- git@work": "hostname github.example.com\n",
	}}).runner()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("https の URL は、資格情報とポートを除いたホストを返す", func(t *testing.T) {
			t.Parallel()

			host, err := hostOf(r, "https://user@github.example.com:8443/example-org/example-api.git")
			require.NoError(t, err)
			assert.Equal(t, "github.example.com", host)
		})

		t.Run("ssh の URL と scp の形は、ユーザー名とポートも渡して、ssh の設定が決めるホストを返す", func(t *testing.T) {
			t.Parallel()

			host, err := hostOf(r, "ssh://git@work/example-org/example-api.git")
			require.NoError(t, err)
			assert.Equal(t, "github.com", host)

			host, err = hostOf(r, "ssh://git@work:2222/example-org/example-api.git")
			require.NoError(t, err)
			assert.Equal(t, "github.example.com", host)

			host, err = hostOf(r, "git+ssh://git@work/example-org/example-api.git")
			require.NoError(t, err)
			assert.Equal(t, "github.com", host)

			host, err = hostOf(r, "ssh://work/example-org/example-api.git")
			require.NoError(t, err)
			assert.Equal(t, "github.com", host)

			host, err = hostOf(r, "work:example-org/example-api.git")
			require.NoError(t, err)
			assert.Equal(t, "github.com", host)
		})

		t.Run("手元のパスなら空を返す", func(t *testing.T) {
			t.Parallel()

			host, err := hostOf(r, "/srv/git/a:b/example-api.git")
			require.NoError(t, err)
			assert.Empty(t, host)

			host, err = hostOf(r, "/srv/git/a://b/example-api.git")
			require.NoError(t, err)
			assert.Empty(t, host)

			host, err = hostOf(r, "../example-api.git")
			require.NoError(t, err)
			assert.Empty(t, host)

			host, err = hostOf(r, "file:///srv/git/example-api.git")
			require.NoError(t, err)
			assert.Empty(t, host)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URL として読めなければ、資格情報を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := hostOf(r, "https://dummy-user:dummy-word@[::1/example-org/example-api.git")

			require.ErrorIs(t, err, errHostUnreadable)
			assert.NotContains(t, err.Error(), "dummy-")
		})

		t.Run("接続を別のコマンドに任せる形なら、名前が ssh の別名と同じでも失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := hostOf(r, "https::https://github.example.com/example-org/example-api.git")
			require.ErrorIs(t, err, errHostUnreadable)

			_, err = hostOf(r, "work::github.example.com/example-org/example-api.git")
			require.ErrorIs(t, err, errHostUnreadable)
		})

		t.Run("知らない方式の URL なら、ホストが github.com でも失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := hostOf(r, "work://github.com/example-org/example-api.git")
			require.ErrorIs(t, err, errHostUnreadable)

			_, err = hostOf(r, "SSH://git@work/example-org/example-api.git")
			require.ErrorIs(t, err, errHostUnreadable)
		})

		t.Run("https の URL にホストが無ければ、手元のパスとみなさずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := hostOf(r, "https:///example-org/example-api.git")

			require.ErrorIs(t, err, errHostUnreadable)
		})
	})
}

func Test_sshHostOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ssh の設定が決めたホストを返す", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{outputs: map[string]string{
				"ssh -G -p 443 -- git@work": "canonicalizehostname false\nhostname github.com\n",
			}}

			var got []string

			r := f.runner()
			r.output = func(name string, args ...string) (string, error) {
				got = args

				return f.output(name, args...)
			}

			host, err := sshHostOf(r, "git@work", "443")

			require.NoError(t, err)
			assert.Equal(t, "github.com", host)
			assert.Equal(t, []string{"-G", "-p", "443", "--", "git@work"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ssh が失敗したら失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: "ssh -G -- work"}

			_, err := sshHostOf(f.runner(), "work", "")

			require.ErrorIs(t, err, errHostUnreadable)
		})

		t.Run("ssh の設定にホストが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{outputs: map[string]string{"ssh -G -- work": "user git\n"}}

			_, err := sshHostOf(f.runner(), "work", "")

			require.ErrorIs(t, err, errHostUnreadable)
		})
	})
}

func Test_inspectOrigin(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("初期タグも環境ブランチも origin に無ければ通す", func(t *testing.T) {
			dir, _ := initRepoWithOrigin(t)
			t.Chdir(dir)

			require.NoError(t, inspectOrigin(readOnlyRunner(&fakeRunner{})))
		})

		t.Run("origin の環境ブランチが HEAD と同じか古いだけなら通す", func(t *testing.T) {
			dir, _ := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/develop")
			git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "initialized")
			git(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/staging")

			require.NoError(t, inspectOrigin(readOnlyRunner(&fakeRunner{})))
		})

		t.Run("初期タグの下の名前のタグが手元にも在れば、先に消えるので通す", func(t *testing.T) {
			dir, _ := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "tag", "-a", initialTag+"/topic", "-m", "topic")
			git(t, dir, "push", "--quiet", "origin", "refs/tags/"+initialTag+"/topic")

			require.NoError(t, inspectOrigin(readOnlyRunner(&fakeRunner{})))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("origin が無ければ止める", func(t *testing.T) {
			t.Chdir(initRepo(t))

			require.ErrorIs(t, inspectOrigin(readOnlyRunner(&fakeRunner{})), errOriginUnreadable)
		})

		t.Run("origin を読めなければ、URL を出さずに止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "remote", "add", "origin", filepath.Join(t.TempDir(), "missing-origin"))

			err := inspectOrigin(readOnlyRunner(&fakeRunner{}))
			require.ErrorIs(t, err, errOriginUnreadable)
			assert.NotContains(t, err.Error(), "missing-origin")
		})

		t.Run("push を拒ませるものが複数あれば、名前を全部出す", func(t *testing.T) {
			dir, _ := initRepoWithOrigin(t)
			t.Chdir(dir)

			other := unrelatedCommit(t, dir)
			git(t, dir, "push", "--quiet", "origin", other+":refs/heads/production",
				"HEAD:refs/heads/staging/topic", "HEAD:refs/tags/"+initialTag)

			err := inspectOrigin(readOnlyRunner(&fakeRunner{}))
			require.ErrorIs(t, err, errOriginBlocksPush)
			assert.Contains(t, err.Error(), "【refs/heads/production, refs/heads/staging/topic, refs/tags/v0.0.0】")
		})

		t.Run("初期タグの下の名前のタグが origin にだけ在れば止める", func(t *testing.T) {
			dir, _ := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "push", "--quiet", "origin", "HEAD:refs/tags/"+initialTag+"/topic")

			err := inspectOrigin(readOnlyRunner(&fakeRunner{}))
			require.ErrorIs(t, err, errOriginBlocksPush)
			assert.Contains(t, err.Error(), "【refs/tags/v0.0.0/topic】")
		})

		t.Run("push 先が読み取り先と違うときは、push 先を見て止める", func(t *testing.T) {
			dir, _ := initRepoWithOrigin(t)
			t.Chdir(dir)

			_, pushed := initRepoWithOrigin(t)
			git(t, dir, "remote", "set-url", "--push", "origin", pushed)
			git(t, dir, "push", "--quiet", "origin", "HEAD:refs/tags/"+initialTag)

			require.ErrorIs(t, inspectOrigin(readOnlyRunner(&fakeRunner{})), errOriginBlocksPush)
		})

		t.Run("push 先が複数あれば、2 つ目も見て止める", func(t *testing.T) {
			dir, first := initRepoWithOrigin(t)
			t.Chdir(dir)

			_, second := initRepoWithOrigin(t)
			git(t, dir, "push", "--quiet", second, "HEAD:refs/tags/"+initialTag)
			git(t, dir, "remote", "set-url", "--push", "origin", first)
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", second)

			require.ErrorIs(t, inspectOrigin(readOnlyRunner(&fakeRunner{})), errOriginBlocksPush)
		})
	})
}

func Test_blocksPush(t *testing.T) {
	t.Parallel()

	const (
		ancestorCall = "git merge-base --is-ancestor aaa HEAD"
		localTagCall = "git for-each-ref --format=%(refname) refs/tags/v0.0.0/topic"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期タグは、手元を見ずに真を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			assert.True(t, blocksPush(f.runner(), "refs/tags/v0.0.0", "aaa"))
			assert.Empty(t, f.calls)
		})

		t.Run("初期タグの下の名前は、手元に在れば偽を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localTagCall: "refs/tags/v0.0.0/topic\n"}}

			assert.False(t, blocksPush(f.runner(), "refs/tags/v0.0.0/topic", "aaa"))
		})

		t.Run("初期タグの下の名前は、手元に無ければ真を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			assert.True(t, blocksPush(f.runner(), "refs/tags/v0.0.0/topic", "aaa"))
		})

		t.Run("初期タグの下の名前は、大文字と小文字だけが違うタグが手元に在っても真を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localTagCall: "refs/tags/v0.0.0/Topic\n"}}

			assert.True(t, blocksPush(f.runner(), "refs/tags/v0.0.0/topic", "aaa"))
		})

		t.Run("初期タグの下の名前は、手元を読めなければ真を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: localTagCall}

			assert.True(t, blocksPush(f.runner(), "refs/tags/v0.0.0/topic", "aaa"))
		})

		t.Run("HEAD の祖先を指す環境ブランチは、偽を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			assert.False(t, blocksPush(f.runner(), "refs/heads/develop", "aaa"))
			assert.Equal(t, []string{ancestorCall}, f.calls)
		})

		t.Run("HEAD の祖先と確かめられない環境ブランチは、真を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: ancestorCall}

			assert.True(t, blocksPush(f.runner(), "refs/heads/develop", "aaa"))
		})

		t.Run("環境ブランチの下の名前は、履歴を見ずに真を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			assert.True(t, blocksPush(f.runner(), "refs/heads/production/topic", "aaa"))
			assert.Empty(t, f.calls)
		})

		t.Run("環境ブランチと名前の途中までが同じだけなら、偽を返す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: ancestorCall}

			assert.False(t, blocksPush(f.runner(), "refs/heads/develop-old", "aaa"))
		})
	})
}

func Test_resetTags(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既存タグをローカルとリモートから消してから初期タグを打つ", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{"git tag": "v1.0.0\nv1.1.0\n"}}

			require.NoError(t, resetTags(f.runner()))
			assert.Equal(t, []string{
				"git tag",
				"git tag -d v1.0.0",
				"git push origin :refs/tags/v1.0.0",
				"git tag -d v1.1.0",
				"git push origin :refs/tags/v1.1.0",
				initialTagCall,
				initialTagPushCall,
			}, f.calls)
		})

		t.Run("タグが 1 件も無ければ削除手順を挟まず初期タグだけを打つ", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{"git tag": "\n  \n"}}

			require.NoError(t, resetTags(f.runner()))
			assert.Equal(t, []string{"git tag", initialTagCall, initialTagPushCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグ一覧を取得できなければ 1 つも消さない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: "git tag"}

			require.ErrorIs(t, resetTags(f.runner()), errFakeCommand)
			assert.Equal(t, []string{"git tag"}, f.calls)
		})

		t.Run("タグの削除に失敗したら初期タグを打たない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{"git tag": "v1.0.0\nv1.1.0\n"},
				failOn:  "git tag -d v1.0.0",
			}

			require.ErrorIs(t, resetTags(f.runner()), errFakeCommand)
			assert.Equal(t, []string{"git tag", "git tag -d v1.0.0"}, f.calls)
		})

		t.Run("初期タグの作成に失敗したら push しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: initialTagCall}

			require.ErrorIs(t, resetTags(f.runner()), errFakeCommand)
			assert.Equal(t, []string{"git tag", initialTagCall}, f.calls)
		})
	})
}

//nolint:paralleltest // ログの出力先はプロセス共通のため並列化できない
func Test_createBranches(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("既存ブランチが無ければ 3 本作ってからまとめて push する", func(t *testing.T) {
			f := &fakeRunner{}

			require.NoError(t, createBranches(f.runner()))
			assert.Equal(t, []string{
				"git branch develop",
				"git branch staging",
				"git branch production",
				branchPushCall,
			}, f.calls)
		})

		t.Run("既に在るブランチは作らずスキップしたことを知らせる", func(t *testing.T) {
			logged := captureLog(t)
			f := &fakeRunner{branches: map[string]bool{"develop": true}}

			require.NoError(t, createBranches(f.runner()))
			assert.Equal(t, []string{"git branch staging", "git branch production", branchPushCall}, f.calls)
			assert.Contains(t, logged(), "ブランチ 【develop】 は既に存在します")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("ブランチの作成に失敗したら push しない", func(t *testing.T) {
			f := &fakeRunner{failOn: "git branch staging"}

			require.ErrorIs(t, createBranches(f.runner()), errFakeCommand)
			assert.Equal(t, []string{"git branch develop", "git branch staging"}, f.calls)
		})

		t.Run("push に失敗したらエラーを返す", func(t *testing.T) {
			f := &fakeRunner{failOn: branchPushCall}

			require.ErrorIs(t, createBranches(f.runner()), errFakeCommand)
		})
	})
}

func Test_moveDefaultBranch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリ名を引いてデフォルトブランチを移し、元のリリースブランチを片付ける", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{
				ghRepoViewCall:              "example-org/example-api\n",
				"git branch --show-current": "release/v1.0.0\n",
			}}

			require.NoError(t, moveDefaultBranch(f.runner()))
			assert.Equal(t, []string{
				ghRepoViewCall,
				"gh api --hostname github.com -X PATCH repos/example-org/example-api -f default_branch=production",
				"git fetch --prune origin",
				"git branch --show-current",
				"git switch production",
				"git branch -D release/v1.0.0",
				"git push origin --delete release/v1.0.0",
			}, f.calls)
		})

		t.Run("元のブランチがリリースブランチでなければ何も消さない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{
				ghRepoViewCall:              "example-org/example-api\n",
				"git branch --show-current": "develop\n",
			}}

			require.NoError(t, moveDefaultBranch(f.runner()))
			assert.Equal(t, "git switch production", f.calls[len(f.calls)-1])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリ名を取得できなければデフォルトブランチを変更しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: ghRepoViewCall}

			require.ErrorIs(t, moveDefaultBranch(f.runner()), errFakeCommand)
			assert.Equal(t, []string{ghRepoViewCall}, f.calls)
		})

		t.Run("デフォルトブランチの変更に失敗したら switch しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{ghRepoViewCall: "example-org/example-api\n"},
				failOn:  "gh api --hostname github.com -X PATCH repos/example-org/example-api -f default_branch=production",
			}

			require.ErrorIs(t, moveDefaultBranch(f.runner()), errFakeCommand)
			assert.NotContains(t, f.calls, "git switch production")
		})

		t.Run("fetch に失敗したら switch しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{ghRepoViewCall: "example-org/example-api\n"},
				failOn:  "git fetch --prune origin",
			}

			require.ErrorIs(t, moveDefaultBranch(f.runner()), errFakeCommand)
			assert.NotContains(t, f.calls, "git switch production")
		})

		t.Run("元のブランチ名を取得できなければ switch しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{ghRepoViewCall: "example-org/example-api\n"},
				failOn:  "git branch --show-current",
			}

			require.ErrorIs(t, moveDefaultBranch(f.runner()), errFakeCommand)
			assert.NotContains(t, f.calls, "git switch production")
		})

		t.Run("デフォルトブランチへ移れなければ元のブランチを消さない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{
					ghRepoViewCall:              "example-org/example-api\n",
					"git branch --show-current": "release/v1.0.0\n",
				},
				failOn: "git switch production",
			}

			require.ErrorIs(t, moveDefaultBranch(f.runner()), errFakeCommand)
			assert.NotContains(t, f.calls, "git branch -D release/v1.0.0")
			assert.NotContains(t, f.calls, "git push origin --delete release/v1.0.0")
		})

		t.Run("元のブランチの片付けに失敗したら成功として終えない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{
				outputs: map[string]string{
					ghRepoViewCall:              "example-org/example-api\n",
					"git branch --show-current": "release/v1.0.0\n",
				},
				failOn: "git branch -D release/v1.0.0",
			}

			require.ErrorIs(t, moveDefaultBranch(f.runner()), errFakeCommand)
		})
	})
}

func Test_runPruneReleaseNotes(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("初期タグのノートとディレクトリを残して他のノートを消す", func(t *testing.T) {
			dir := t.TempDir()
			noteDir := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(filepath.Join(noteDir, "archive"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(noteDir, initialTag+".md"), []byte("keep"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
			t.Chdir(dir)

			require.NoError(t, runPruneReleaseNotes())
			assert.FileExists(t, filepath.Join(noteDir, initialTag+".md"))
			assert.NoFileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
			assert.DirExists(t, filepath.Join(noteDir, "archive"))
		})

		t.Run("リリースノートのディレクトリが無ければ何もせず成功する", func(t *testing.T) {
			t.Chdir(t.TempDir())

			require.NoError(t, runPruneReleaseNotes())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("置き場所がディレクトリとして読めなければ黙って飛ばさずエラーにする", func(t *testing.T) {
			dir := t.TempDir()
			notePath := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(filepath.Dir(notePath), 0o750))
			require.NoError(t, os.WriteFile(notePath, nil, 0o600))
			t.Chdir(dir)

			require.Error(t, runPruneReleaseNotes())
		})

		// 消せなかったノートを黙って飛ばすと、初期化後のリポジトリに前身のリリース履歴が残る。
		t.Run("ノートを消せなければどのファイルかを含むエラーにする", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("特権実行では書き込み権限を落としても unlink が通ってしまい、削除の失敗を作れない")
			}

			dir := t.TempDir()
			noteDir := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(noteDir, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
			// ディレクトリは走査に実行ビットが要るため 0600 以下にはできない。書き込みビットだけを落とす。
			require.NoError(t, os.Chmod(noteDir, 0o500))       //nolint:gosec // 削除を失敗させるためディレクトリの権限を落とす
			t.Cleanup(func() { _ = os.Chmod(noteDir, 0o750) }) //nolint:gosec // t.TempDir を後片付けできるよう権限を戻す
			t.Chdir(dir)

			err := runPruneReleaseNotes()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to remove v1.0.0.md")
		})
	})
}

// bootstrappableRunner は、bootstrap の手順を最後まで通せる出力を備えた実行器を返します。
func bootstrappableRunner() *fakeRunner {
	return &fakeRunner{outputs: map[string]string{
		hostCall:                    gitHubURL,
		ghRepoViewCall:              "example-org/example-api\n",
		"git branch --show-current": "develop\n",
	}}
}

// writeReleaseNotes は、初期タグのノートと破棄対象のノートを持つ作業ディレクトリへ移り、
// ノートの置き場所の絶対パスを返します。
func writeReleaseNotes(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	noteDir := filepath.Join(dir, releaseNoteDir)
	require.NoError(t, os.MkdirAll(noteDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, initialTag+".md"), []byte("keep"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
	t.Chdir(dir)

	return noteDir
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_execute(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("preflight は、差し替えた実行層を使わずに確かめる", func(t *testing.T) {
			t.Chdir(initRepo(t))
			f := bootstrappableRunner()

			require.NoError(t, execute(f.runner(), []string{"preflight"}))
			assert.Empty(t, f.calls)
		})

		t.Run("bootstrap は差し替えた実行層で手順を進める", func(t *testing.T) {
			t.Chdir(initRepo(t))
			f := bootstrappableRunner()

			require.NoError(t, execute(f.runner(), []string{"bootstrap"}))
			assert.Contains(t, f.calls, initialTagCall)
			assert.Contains(t, f.calls, branchPushCall)
		})

		t.Run("prune-release-notes は初期タグ以外のノートを消す", func(t *testing.T) {
			noteDir := writeReleaseNotes(t)
			f := bootstrappableRunner()

			require.NoError(t, execute(f.runner(), []string{"prune-release-notes"}))
			assert.FileExists(t, filepath.Join(noteDir, initialTag+".md"))
			assert.NoFileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
			assert.Empty(t, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("サブコマンドが無ければ使い方を示して手順を 1 つも実行しない", func(t *testing.T) {
			f := bootstrappableRunner()

			require.ErrorIs(t, execute(f.runner(), nil), errUsage)
			assert.Empty(t, f.calls)
		})

		t.Run("未知のサブコマンドでは手順を 1 つも実行しない", func(t *testing.T) {
			f := bootstrappableRunner()

			require.ErrorIs(t, execute(f.runner(), []string{"bogus"}), errUnknownSubcommand)
			assert.Empty(t, f.calls)
		})

		t.Run("preflight の中止をそのまま返す", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "tag", initialTag)
			t.Chdir(dir)

			require.ErrorIs(t, execute(bootstrappableRunner().runner(), []string{"preflight"}), errInitialTagExists)
		})

		t.Run("bootstrap は、preflight の後に手元が変わっていれば、手順を 1 つも実行しない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			require.NoError(t, execute(bootstrappableRunner().runner(), []string{"preflight"}))
			git(t, dir, "branch", "develop/topic")

			f := bootstrappableRunner()
			require.ErrorIs(t, execute(f.runner(), []string{"bootstrap"}), errBranchNotCreatable)
			assert.Equal(t, []string{hostCall, configCall, pushURLCall, pushHostCall, pushURLCall, originRefsCall}, f.calls)
		})

		t.Run("bootstrap は、preflight の後に remote が増えていれば、手順を 1 つも実行しない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			require.NoError(t, execute(bootstrappableRunner().runner(), []string{"preflight"}))
			addRemotes(t, dir, "upstream")

			f := bootstrappableRunner()
			require.ErrorIs(t, execute(f.runner(), []string{"bootstrap"}), errOtherRemotes)
			assert.Equal(t, []string{hostCall, configCall, pushURLCall, pushHostCall, pushURLCall, originRefsCall}, f.calls)
		})

		t.Run("bootstrap は、origin を調べて止まる場合、手順を 1 つも実行しない", func(t *testing.T) {
			dir, origin := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "tag", "v1.0.0")
			git(t, dir, "push", "--quiet", "origin", "v1.0.0", "HEAD:refs/heads/staging/topic")

			localBefore, originBefore := refsOf(t, dir), refsOf(t, origin)

			f := &fakeRunner{outputs: map[string]string{hostCall: gitHubURL}}
			require.ErrorIs(t, execute(readOnlyRunner(f), []string{"bootstrap"}), errOriginBlocksPush)
			assert.Empty(t, f.calls)
			assert.Equal(t, localBefore, refsOf(t, dir))
			assert.Equal(t, originBefore, refsOf(t, origin))
		})

		t.Run("bootstrap は、origin が github.com に無ければ、手順を 1 つも実行しない", func(t *testing.T) {
			dir, origin := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "tag", "v1.0.0")
			git(t, dir, "push", "--quiet", "origin", "v1.0.0")

			localBefore, originBefore := refsOf(t, dir), refsOf(t, origin)

			f := &fakeRunner{outputs: map[string]string{hostCall: "https://github.example.com/example-org/example-api\n"}}
			require.ErrorIs(t, execute(readOnlyRunner(f), []string{"bootstrap"}), errHostNotGitHub)
			assert.Empty(t, f.calls)
			assert.Equal(t, localBefore, refsOf(t, dir))
			assert.Equal(t, originBefore, refsOf(t, origin))
		})

		t.Run("bootstrap は、push 先に URL の書き換えが二重に掛かるなら、origin に問い合わせる前に止める", func(t *testing.T) {
			dir, origin := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "remote", "set-url", "origin", "first:example-api.git")
			git(t, dir, "config", "url.second:.insteadOf", "first:")
			git(t, dir, "config", "url."+origin+"/.insteadOf", "second:")
			git(t, dir, "tag", "v1.0.0")

			before := refsOf(t, dir)

			f := &fakeRunner{outputs: map[string]string{hostCall: gitHubURL}}
			r := readOnlyRunner(f)
			ask := r.output
			asked := make([]string, 0)
			r.output = func(name string, args ...string) (string, error) {
				asked = append(asked, step{name: name, args: args}.String())

				return ask(name, args...)
			}

			require.ErrorIs(t, execute(r, []string{"bootstrap"}), errRewrittenTwice)
			assert.Equal(t, []string{hostCall, configCall, pushURLCall, getURLCall + "second:example-api.git"}, asked)
			assert.Empty(t, f.calls)
			assert.Equal(t, before, refsOf(t, dir))
		})

		t.Run("bootstrap は、GIT_CONFIG が在れば、設定を読む前に止める", func(t *testing.T) {
			t.Setenv("GIT_CONFIG", os.DevNull)

			f := bootstrappableRunner()

			require.ErrorIs(t, execute(f.runner(), []string{"bootstrap"}), errConfigOverridden)
			assert.Equal(t, []string{hostCall}, f.calls)
		})

		t.Run("bootstrap は、push 先の URL に改行が在れば、手順を 1 つも実行しない", func(t *testing.T) {
			dir, origin := initRepoWithOrigin(t)
			t.Chdir(dir)
			git(t, dir, "remote", "set-url", "--push", "origin", origin+"\n"+origin)
			git(t, dir, "tag", "v1.0.0")

			before := refsOf(t, dir)

			f := &fakeRunner{outputs: map[string]string{hostCall: gitHubURL}}
			require.ErrorIs(t, execute(readOnlyRunner(f), []string{"bootstrap"}), errHostUnreadable)
			assert.Empty(t, f.calls)
			assert.Equal(t, before, refsOf(t, dir))
		})

		t.Run("bootstrap は、push 先の接続を別のコマンドに任せる設定なら、origin に問い合わせる前に止める", func(t *testing.T) {
			f := bootstrappableRunner()
			f.outputs[configCall] = "remote.origin.vcs\nwork\x00"

			require.ErrorIs(t, execute(f.runner(), []string{"bootstrap"}), errHostUnreadable)
			assert.Equal(t, []string{hostCall, configCall}, f.calls)
		})

		t.Run("bootstrap は、preflight の後に push 先が別のホストへ変わっていれば、手順を 1 つも実行しない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			f := bootstrappableRunner()
			r := f.runner()
			r.output = func(name string, args ...string) (string, error) {
				answer, err := f.output(name, args...)
				if err == nil && slices.Contains(f.calls, originRefsCall) && f.calls[len(f.calls)-1] == pushURLCall {
					return "https://github.example.com/origin/example-api.git\n", nil
				}

				return answer, err
			}

			require.ErrorIs(t, execute(r, []string{"bootstrap"}), errHostNotGitHub)
			assert.Equal(t, []string{
				hostCall, configCall, pushURLCall, pushHostCall, pushURLCall, originRefsCall,
				configCall, pushURLCall, getURLCall + "https://github.example.com/origin/example-api.git",
			}, f.calls)
		})

		t.Run("bootstrap の失敗をそのまま返す", func(t *testing.T) {
			t.Chdir(initRepo(t))
			f := bootstrappableRunner()
			f.failOn = "git tag"

			require.ErrorIs(t, execute(f.runner(), []string{"bootstrap"}), errFakeCommand)
		})

		t.Run("prune-release-notes の失敗をそのまま返す", func(t *testing.T) {
			dir := t.TempDir()
			notePath := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(filepath.Dir(notePath), 0o750))
			require.NoError(t, os.WriteFile(notePath, nil, 0o600))
			t.Chdir(dir)

			require.Error(t, execute(bootstrappableRunner().runner(), []string{"prune-release-notes"}))
		})
	})
}

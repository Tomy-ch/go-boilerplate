package ghtarget

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errFakeCommand = xerrors.New("fake command failed")

// failingAt は、呼ばれたコマンドを記録し、call だけを失敗させる Output を返します。
func failingAt(call string) (Output, *[]string) {
	calls := make([]string, 0)

	return func(name string, args ...string) (string, error) {
		current := strings.Join(append([]string{name}, args...), " ")
		calls = append(calls, current)

		if current == call {
			return "", errFakeCommand
		}

		return output(name, args...)
	}, &calls
}

func output(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output() //nolint:gosec,noctx // 試験の中で決めた git の読み取りだけを走らせる

	return string(out), err
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	//nolint:gosec // 引数はテスト内で組み立てた一時ディレクトリのパスと固定値
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

// isolateGit は、このテストが起動する git を、外から渡された環境変数と設定から切り離します。
// GIT_DIR などが残ると、作業ディレクトリに関わらず、別のリポジトリを変えます。
func isolateGit(t *testing.T) {
	t.Helper()

	names, err := exec.CommandContext(t.Context(), "git", "rev-parse", "--local-env-vars").Output()
	require.NoError(t, err)

	for name := range strings.FieldsSeq(string(names)) {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_NAMESPACE", "")
	t.Setenv("GIT_TEMPLATE_DIR", t.TempDir())
}

func initRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GH_REPO", "")
	isolateGit(t)

	dir := t.TempDir()

	git(t, dir, "init", "--quiet")

	return dir
}

func addRemotes(t *testing.T, dir string, names ...string) {
	t.Helper()

	for _, name := range names {
		git(t, dir, "remote", "add", name, "https://example.com/"+name+"/example-api.git")
	}
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func TestInspect(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("remote が origin だけで、gh の既定が決まっていなければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			require.NoError(t, Inspect(output))
		})

		t.Run("gh の既定が origin なら通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			require.NoError(t, Inspect(output))
		})

		t.Run("gh の既定が 2 回書かれ、後の値が origin なら通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			require.NoError(t, Inspect(output))
		})

		t.Run("remote が 1 つも無ければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			require.NoError(t, Inspect(output))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("GH_REPO が在れば、origin と同じリポジトリでも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			t.Setenv("GH_REPO", "origin/example-api")

			require.ErrorIs(t, Inspect(output), ErrOverridden)
		})

		t.Run("origin のほかに remote が在れば、gh の既定が origin でも、その名前を出して止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin", "upstream")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			err := Inspect(output)
			require.ErrorIs(t, err, ErrOtherRemotes)
			assert.Contains(t, err.Error(), "【upstream】")
		})

		t.Run("origin のほかの remote が複数在れば、名前を全部出す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "backup", "origin", "upstream")

			err := Inspect(output)
			require.ErrorIs(t, err, ErrOtherRemotes)
			assert.Contains(t, err.Error(), "【backup, upstream】")
		})

		t.Run("origin が無く、ほかの remote だけが在れば止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "backup")

			err := Inspect(output)
			require.ErrorIs(t, err, ErrOtherRemotes)
			assert.Contains(t, err.Error(), "【backup】")
		})

		t.Run("gh の既定が別のリポジトリの名前なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")

			require.ErrorIs(t, Inspect(output), ErrMarked)
		})

		t.Run("gh の既定が origin 自身の名前で書かれていても止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "origin/example-api")

			require.ErrorIs(t, Inspect(output), ErrMarked)
		})

		t.Run("gh の既定が 2 回書かれ、後の値が別のリポジトリの名前なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")

			require.ErrorIs(t, Inspect(output), ErrMarked)
		})

		t.Run("origin の読み取り先と push 先が違うリポジトリなら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/fork/example-api.git")

			require.ErrorIs(t, Inspect(output), ErrOriginSplit)
		})

		t.Run("git リポジトリでなければ止まる", func(t *testing.T) {
			t.Setenv("GH_REPO", "")
			isolateGit(t)
			t.Chdir(t.TempDir())

			require.Error(t, Inspect(output))
		})

		t.Run("remote の一覧を読めなければ、その失敗を返して先へ進まない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			failing, calls := failingAt("git remote")

			require.ErrorIs(t, Inspect(failing), errFakeCommand)
			assert.Equal(t, []string{"git remote"}, *calls)
		})

		t.Run("gh の既定を読めなければ、その失敗を返して止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			failing, _ := failingAt("git config --default  --get remote.origin.gh-resolved")

			require.ErrorIs(t, Inspect(failing), errFakeCommand)
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_inspectOriginURLs(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("push 先を別に決めていなければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			require.NoError(t, inspectOriginURLs(output))
		})

		t.Run("読み取りと push で接続の方式だけが違えば通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "git@example.com:origin/example-api.git")

			require.NoError(t, inspectOriginURLs(output))
		})

		t.Run("読み取りと push でホストの名前だけが違えば通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "git@work-alias:origin/example-api.git")

			require.NoError(t, inspectOriginURLs(output))
		})

		t.Run("push 先が複数在っても、全部が同じリポジトリなら通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/origin/example-api.git")
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", "git@example.com:origin/example-api.git")

			require.NoError(t, inspectOriginURLs(output))
		})

		t.Run("所有者と名前の大文字と小文字だけが違えば通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/Origin/Example-API.git")

			require.NoError(t, inspectOriginURLs(output))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("push 先が別の所有者のリポジトリなら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/fork/example-api.git")

			require.ErrorIs(t, inspectOriginURLs(output), ErrOriginSplit)
		})

		t.Run("push 先の 1 つだけが別のリポジトリでも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/origin/example-api.git")
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", "https://example.com/origin/mirror.git")

			require.ErrorIs(t, inspectOriginURLs(output), ErrOriginSplit)
		})

		t.Run("push 先の最初の 1 つだけが別のリポジトリでも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/origin/mirror.git")
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", "https://example.com/origin/example-api.git")

			require.ErrorIs(t, inspectOriginURLs(output), ErrOriginSplit)
		})

		t.Run("git の設定が push 先だけを別のリポジトリへ書き換えるなら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "url.https://example.com/fork/.pushInsteadOf", "https://example.com/origin/")

			require.ErrorIs(t, inspectOriginURLs(output), ErrOriginSplit)
		})

		t.Run("読み取り先を読めなければ、その失敗を返し、push 先を見ない", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			failing, calls := failingAt("git remote get-url origin")

			require.ErrorIs(t, inspectOriginURLs(failing), errFakeCommand)
			assert.Equal(t, []string{"git remote get-url origin"}, *calls)
		})

		t.Run("push 先を読めなければ、その失敗を返して止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			failing, _ := failingAt("git remote get-url --push --all origin")

			require.ErrorIs(t, inspectOriginURLs(failing), errFakeCommand)
		})

		t.Run("origin が無ければ止まる", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			require.Error(t, inspectOriginURLs(output))
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_originURLs(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("何も指定しなければ、読み取り先を返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/fork/example-api.git")

			got, err := originURLs(output)
			require.NoError(t, err)
			assert.Equal(t, "https://example.com/origin/example-api.git\n", got)
		})

		t.Run("読み取り先が複数在れば、最初の 1 つだけを返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--add", "origin", "https://example.com/b/two.git")

			got, err := originURLs(output)
			require.NoError(t, err)
			assert.Equal(t, "https://example.com/origin/example-api.git\n", got)
		})

		t.Run("push 先を指定すれば、push 先を全部返す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "https://example.com/a/one.git")
			git(t, dir, "remote", "set-url", "--push", "--add", "origin", "https://example.com/b/two.git")

			got, err := originURLs(output, "--push", "--all")
			require.NoError(t, err)
			assert.Equal(t, "https://example.com/a/one.git\nhttps://example.com/b/two.git\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("origin が無ければ失敗する", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)

			_, err := originURLs(output)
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

func Test_parseLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の行と前後の空白を除いて、1 行ずつ返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"origin", "upstream"}, parseLines("origin\n\n  upstream \n"))
		})

		t.Run("空なら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, parseLines(""))
		})
	})
}

package ghtarget

import (
	"os"
	"os/exec"
	"path/filepath"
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

// addBareMark は、gh の既定の印を、値の無い形で書き足します。git config では、この形を書けません。
func addBareMark(t *testing.T, dir string) {
	t.Helper()

	path := filepath.Join(dir, ".git", "config")
	written, err := os.ReadFile(path) //nolint:gosec // テスト内で組み立てた一時ディレクトリのパス
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(written, "[remote \"origin\"]\n\tgh-resolved\n"...), 0o600))
}

func addRemotes(t *testing.T, dir string, names ...string) {
	t.Helper()

	for _, name := range names {
		git(t, dir, "remote", "add", name, "https://example.com/"+name+"/example-api.git")
	}
}

//nolint:paralleltest // 環境変数を変えるため並列化できない
func TestInspectSettings(t *testing.T) {
	const listCall = "git config --null --list"

	t.Run("正常系", func(t *testing.T) {
		t.Run("接続を変える設定が無ければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")

			require.NoError(t, InspectSettings(output))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("GIT_CONFIG が在れば、設定を読む前に止める", func(t *testing.T) {
			initRepo(t)
			t.Setenv("GIT_CONFIG", os.DevNull)

			failing, calls := failingAt(listCall)

			require.ErrorIs(t, InspectSettings(failing), ErrConfigOverridden)
			assert.Empty(t, *calls)
		})

		t.Run("接続を別のコマンドに任せる設定が在れば、値が空でも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "remote.origin.vcs", "")

			require.ErrorIs(t, InspectSettings(output), ErrDelegated)
		})

		t.Run("設定を読めなければ、その失敗を返して止める", func(t *testing.T) {
			initRepo(t)

			failing, _ := failingAt(listCall)

			require.ErrorIs(t, InspectSettings(failing), errFakeCommand)
		})
	})
}

func Test_valuesOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ名前の値を、値の無い物も含めて、書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			listed := func(string, ...string) (string, error) {
				return "a.key\none\x00a.other\nx\x00a.key\x00a.key\ntwo\nlines\x00", nil
			}

			got, err := valuesOf(listed, "a.key")
			require.NoError(t, err)
			assert.Equal(t, []string{"one", "", "two\nlines"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			failing, _ := failingAt("git config --null --list")

			_, err := valuesOf(failing, "a.key")
			require.ErrorIs(t, err, errFakeCommand)
		})
	})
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

		t.Run("gh の既定に値が無ければ通す", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			addBareMark(t, dir)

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

		t.Run("gh の既定が 2 回書かれ、後の値が origin でも、先の値が別のリポジトリの名前なら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "base")

			require.ErrorIs(t, Inspect(output), ErrMarked)
		})

		t.Run("gh の既定が別のリポジトリの名前で、その後に値の無い印が在っても止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "config", "--add", "remote.origin.gh-resolved", "example-org/other")
			addBareMark(t, dir)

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

			outside := t.TempDir()
			dir := filepath.Join(outside, "work")
			require.NoError(t, os.Mkdir(dir, 0o750))
			t.Setenv("GIT_CEILING_DIRECTORIES", outside)
			t.Chdir(dir)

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

			failing, calls := failingAt("git config --null --list")

			require.ErrorIs(t, Inspect(failing), errFakeCommand)
			assert.Equal(t, []string{"git remote", "git config --null --list"}, *calls)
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

		t.Run("読み取り先が URL で push 先が手元のパスなら、末尾の所有者と名前が同じでも止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			addRemotes(t, dir, "origin")
			git(t, dir, "remote", "set-url", "--push", "origin", "/srv/mirror/origin/example-api.git")

			require.ErrorIs(t, inspectOriginURLs(output), ErrOriginSplit)
		})

		t.Run("手元のパスどうしで、末尾の所有者と名前だけが同じなら止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "remote", "add", "origin", "/srv/one/origin/example-api.git")
			git(t, dir, "remote", "set-url", "--push", "origin", "/srv/two/origin/example-api.git")

			require.ErrorIs(t, inspectOriginURLs(output), ErrOriginSplit)
		})

		t.Run("作業ツリーの根を読めなければ、その失敗を返して止める", func(t *testing.T) {
			dir := initRepo(t)
			t.Chdir(dir)
			git(t, dir, "remote", "add", "origin", "../example-api.git")

			failing, _ := failingAt("git rev-parse --show-toplevel")

			require.ErrorIs(t, inspectOriginURLs(failing), errFakeCommand)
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

func Test_sameRepository(t *testing.T) {
	t.Parallel()

	same := func(t *testing.T, a, b string) bool {
		t.Helper()

		got, err := sameRepository(output, a, b)
		require.NoError(t, err)

		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ssh と https の書き方だけが違えば、同じと見る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, same(t, "https://example.com/team/api.git", "git@example.com:team/api.git"))
		})

		t.Run("file の URL とパスが同じ場所を指せば、同じと見る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, same(t, "file:///srv/team/api.git", "/srv/team/api.git"))
		})

		t.Run("片方だけが手元のパスなら、違うと見る", func(t *testing.T) {
			t.Parallel()

			assert.False(t, same(t, "/srv/team/api.git", "https://example.com/team/api.git"))
			assert.False(t, same(t, "git@example.com:team/api.git", "file:///srv/team/api.git"))
		})

		t.Run("手元のパスでは、大文字と小文字を区別する", func(t *testing.T) {
			t.Parallel()

			assert.False(t, same(t, "/missing/team/api.git", "/missing/Team/api.git"))
		})
	})
}

func Test_localPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスは、相対でも、後ろにコロンを含んでも、手元のパスと見る", func(t *testing.T) {
			t.Parallel()

			got, local := localPath("/srv/api.git")
			assert.True(t, local)
			assert.Equal(t, "/srv/api.git", got)

			got, local = localPath("../api.git")
			assert.True(t, local)
			assert.Equal(t, "../api.git", got)

			got, local = localPath("api")
			assert.True(t, local)
			assert.Equal(t, "api", got)

			got, local = localPath("./a:b")
			assert.True(t, local)
			assert.Equal(t, "./a:b", got)
		})

		t.Run("file の URL は、書き換えられた文字を戻したパスにする", func(t *testing.T) {
			t.Parallel()

			got, local := localPath("file:///srv/my%20team/api.git")
			assert.True(t, local)
			assert.Equal(t, "//srv/my team/api.git", got)
		})

		t.Run("ほかの URL と scp の形は、手元のパスと見ない", func(t *testing.T) {
			t.Parallel()

			_, local := localPath("https://example.com/a/b")
			assert.False(t, local)

			_, local = localPath("ssh://git@example.com/a/b")
			assert.False(t, local)

			_, local = localPath("git@example.com:a/b")
			assert.False(t, local)

			_, local = localPath("work:a/b")
			assert.False(t, local)
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_samePlace(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("相対パスは、下の階層で走らせても、作業ツリーの根から読む", func(t *testing.T) {
			dir := initRepo(t)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub", "api.git"), 0o750))
			require.NoError(t, os.Mkdir(filepath.Join(dir, "api.git"), 0o750))
			t.Chdir(filepath.Join(dir, "sub"))

			got, err := samePlace(output, "api.git", filepath.Join(dir, "api.git"))
			require.NoError(t, err)
			assert.True(t, got)

			got, err = samePlace(output, "api.git", filepath.Join(dir, "sub", "api.git"))
			require.NoError(t, err)
			assert.False(t, got)
		})

		t.Run("別の名前のリンクでも、同じ場所を指せば同じと見る", func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "api.git"), 0o750))
			require.NoError(t, os.Symlink(filepath.Join(dir, "api.git"), filepath.Join(dir, "link")))

			got, err := samePlace(output, filepath.Join(dir, "link"), filepath.Join(dir, "api.git"))
			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("場所が無くても、書き方をそろえて同じなら同じと見る", func(t *testing.T) {
			got, err := samePlace(output, "/missing/api.git/", "/missing/./api.git")
			require.NoError(t, err)
			assert.True(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("作業ツリーの根を読めなければ失敗する", func(t *testing.T) {
			failing, _ := failingAt("git rev-parse --show-toplevel")

			_, err := samePlace(failing, "api.git", "/srv/api.git")
			require.ErrorIs(t, err, errFakeCommand)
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

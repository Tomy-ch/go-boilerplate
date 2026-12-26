package origin

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const target = "github.com/example/project"

func TestParse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpsのURLを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("https://github.com/example/project.git\n")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run(".gitの無いURLを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("https://github.com/example/project")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("末尾の区切りを除く", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("https://github.com/example/project/")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("既定のポートを書いたURLを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("https://github.com:443/example/project")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("資格情報のあるURLから宛先だけを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("https://token@github.com/example/project.git")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("scpの書き方を読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("git@github.com:example/project.git")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("scpの書き方で区切りから始まるパスを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("git@github.com:/example/project.git")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("利用者の無いscpの書き方を読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("github.com:example/project")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("sshのURLを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("ssh://git@github.com:22/example/project.git")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("443番のsshのホストをgithub.comに直す", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("ssh://git@ssh.github.com:443/example/project.git")

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("github.com以外のホストと、点を含む名前を保つ", func(t *testing.T) {
			t.Parallel()

			got, err := Parse("git@ghe.example.com:team/project.js.git")

			require.NoError(t, err)
			assert.Equal(t, "ghe.example.com/team/project.js", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空文字を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("絶対パスを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("/srv/git/example/project.git")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("相対パスを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("../project.git")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("ファイルのURLを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("file:///srv/example/project.git")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("httpを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("http://github.com/example/project.git")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("既定でないポートを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com:8443/example/project.git")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("名前の無いパスを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com/example")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run(".gitだけの名前を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com/example/.git")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("親を指す名前を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com/example/..")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("余分なパスを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com/example/project/extra")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("問い合わせのあるURLを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com/example/project?q=1")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("断片のあるURLを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://github.com/example/project#main")

			require.ErrorIs(t, err, errRepository)
		})

		t.Run("ハイフンで始まるホストを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("ssh://-bexample.com/example/project")

			require.ErrorIs(t, err, errHost)
		})

		t.Run("scpの書き方でハイフンで始まるホストを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("-bexample.com:example/project")

			require.ErrorIs(t, err, errHost)
		})

		t.Run("SSHの別名は、理由を分けて拒む", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("git@github-work:example/project.git")

			require.ErrorIs(t, err, errAlias)
			assert.ErrorContains(t, err, "git remote set-url origin")
		})

		t.Run("拒んだURLの資格情報をエラーに含めない", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://user:secret@github.com/example")

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret")
		})

		t.Run("URLとして読めないときも、資格情報をエラーに含めない", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("https://user:secret@github.com/%zz")

			require.ErrorIs(t, err, errRepository)
			assert.NotContains(t, err.Error(), "secret")
		})
	})
}

func TestRead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("originだけを照会する", func(t *testing.T) {
			t.Parallel()

			var asked []string

			got, err := Read(func(args ...string) (string, error) {
				asked = args

				return "git@github.com:example/project.git\n", nil
			})

			require.NoError(t, err)
			assert.Equal(t, target, got)
			assert.Equal(t, []string{"config", "--local", "--get-all", "remote.origin.url"}, asked)
		})

		t.Run("URLが複数あれば、最初のものを読む", func(t *testing.T) {
			t.Parallel()

			got, err := Read(answering("git@github.com:example/project.git\ngit@github.com:example/mirror.git\n", nil))

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})

		t.Run("利用者の設定にURLの書き換えがあっても、リポジトリに書かれたとおりに読む", func(t *testing.T) {
			t.Parallel()

			git := rewriting(t, "https://github.com/example/")
			_, err := git("remote", "add", "origin", "https://github.com/example/project.git")
			require.NoError(t, err)

			rewritten, err := git("remote", "get-url", "origin")
			require.NoError(t, err)
			require.Contains(t, rewritten, "/elsewhere/")

			got, err := Read(git)

			require.NoError(t, err)
			assert.Equal(t, target, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("originが無ければ理由を示す", func(t *testing.T) {
			t.Parallel()

			_, err := Read(answering("", xerrors.New("no such remote")))

			require.ErrorIs(t, err, errMissing)
		})

		t.Run("利用者の設定で展開する短縮形なら、直し方を示して拒む", func(t *testing.T) {
			t.Parallel()

			git := rewriting(t, "short:")
			_, err := git("remote", "add", "origin", "short:project")
			require.NoError(t, err)

			_, err = Read(git)

			require.ErrorIs(t, err, errRepository)
			assert.ErrorContains(t, err, "git remote set-url origin")
		})
	})
}

func TestView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("originを明示して照会し、いまのURLを返す", func(t *testing.T) {
			t.Parallel()

			var asked []string

			got, err := View(answering("git@github.com:example/project.git", nil), func(args ...string) (string, error) {
				asked = args

				return `{"url":"https://github.com/example/renamed"}`, nil
			})

			require.NoError(t, err)
			assert.Equal(t, "https://github.com/example/renamed", got.String())
			assert.Equal(t, []string{"repo", "view", target, "--json", "url"}, asked)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("originをghで確認できなければ、宛先を示して失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := View(answering("git@github.com:example/project.git", nil), answering("", xerrors.New("not found")))

			require.ErrorIs(t, err, errUnverified)
			assert.Contains(t, err.Error(), target)
		})

		t.Run("originが無ければ、ghを呼ばない", func(t *testing.T) {
			t.Parallel()

			_, err := View(answering("", xerrors.New("no such remote")), func(...string) (string, error) {
				t.Error("gh を呼んだ")

				return "", nil
			})

			require.ErrorIs(t, err, errMissing)
		})

		t.Run("答えがJSONでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := View(answering("git@github.com:example/project.git", nil), answering("{", nil))

			require.ErrorIs(t, err, errView)
		})

		t.Run("答えにURLが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := View(answering("git@github.com:example/project.git", nil), answering("{}", nil))

			require.ErrorIs(t, err, errView)
		})
	})
}

func Test_parseURL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("scpの書き方をsshのURLに直す", func(t *testing.T) {
			t.Parallel()

			got, err := parseURL("git@github.com:/a/b")

			require.NoError(t, err)
			assert.Equal(t, "ssh://github.com/a/b", got.String())
		})

		t.Run("スキームのあるURLは、scpの書き方とみなさない", func(t *testing.T) {
			t.Parallel()

			got, err := parseURL("https://github.com/a/b")

			require.NoError(t, err)
			assert.Equal(t, "https://github.com/a/b", got.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URLとして読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseURL("https://%zz")

			require.Error(t, err)
		})
	})
}

func Test_isWebOrSSH(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sshはポートを問わない", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isWebOrSSH(&url.URL{Scheme: "ssh", Host: "h:2222"}))
		})

		t.Run("httpsは既定のポートだけを通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isWebOrSSH(&url.URL{Scheme: "https", Host: "h"}))
			assert.True(t, isWebOrSSH(&url.URL{Scheme: "https", Host: "h:443"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpと、既定でないポートのhttpsを通さない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isWebOrSSH(&url.URL{Scheme: "http", Host: "h"}))
			assert.False(t, isWebOrSSH(&url.URL{Scheme: "https", Host: "h:8443"}))
		})
	})
}

func answering(out string, err error) Command {
	return func(...string) (string, error) { return out, err }
}

// rewriting は、prefix で始まる URL を別の持ち主の URL に書き換える利用者の設定で、空のリポジトリの git を動かします。
func rewriting(t *testing.T, prefix string) Command {
	t.Helper()

	dir := t.TempDir()
	config := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(config, []byte("[url \"https://github.com/elsewhere/\"]\n\tinsteadOf = "+prefix+"\n"), 0o600))

	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // args はテストが決める
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_GLOBAL=" + config, "GIT_CONFIG_SYSTEM=" + os.DevNull}

		out, err := cmd.Output()

		return string(out), err
	}

	_, err := git("init", "--template=", "-q")
	require.NoError(t, err)

	return git
}

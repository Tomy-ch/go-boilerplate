package main

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sendScript = ".agents/closed-loop/send.sh"
	waitLimit  = 20 * time.Second
	waitStep   = 10 * time.Millisecond

	// fakeGo は、呼び出しを控え、ビルドの代わりに、引数を控えるだけの道具を置く go です。
	fakeGo = `#!/bin/sh
echo "go $1 $2 $5 GOROOT=${GOROOT-unset} GIT=${GIT_DIR-}${GIT_CONFIG_COUNT-}" >>"${CALLS}"
echo "合成のビルドの出力"
while [ -e "${CALLS}.blocked" ]; do sleep 0.1; done
[ ! -e "${CALLS}.stale" ] || [ "$2" != -mod=vendor ] || exit 1
[ ! -e "${CALLS}.broken" ] || { echo "合成のビルドの誤り" >&2; exit 1; }
cat >"$4" <<'TOOL'
#!/bin/sh
trap 'echo "tool stopped" >>"${CALLS}"; exit 1' TERM
echo "tool $*" >>"${CALLS}"
while [ -e "${CALLS}.sending" ]; do sleep 0.1; done
echo "合成の結果"
[ ! -e "${CALLS}.failing" ] || exit 7
TOOL
chmod +x "$4"
`
	fakeGitHub = `#!/bin/sh
echo "gh $1 $2" >>"${CALLS}"
case "$1 $2" in
"repo view") echo "target $3" >>"${CALLS}"; echo '{"url":"https://github.com/example/feedback"}' ;;
"api "*) echo '[[]]' ;;
"label list" | "pr list") echo '[]' ;;
"issue create") echo 'https://github.com/example/feedback/issues/321' ;;
*) exit 1 ;;
esac
`
	fakeMarks = "#!/bin/sh\necho \"marks $*\" >>\"${CALLS}\"\n"
)

// checkout は、送出のスクリプトと、偽の go と打刻のスクリプトを置いた合成のリポジトリです。
type checkout struct {
	t                    *testing.T
	dir, home, temp, bin string
	calls                string
	environ              []string
}

func Test_sendScript(t *testing.T) {
	t.Parallel()

	const (
		built   = "go build -mod=vendor ./scripts/agent/closed-loop GOROOT=unset GIT="
		rebuilt = "go build -mod=readonly ./scripts/agent/closed-loop GOROOT=unset GIT="
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ビルドし、残った打刻を移してから、Claudeの記録の置き場を渡して送る", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			out, code := c.send()

			assert.Zero(t, code)
			assert.Equal(t, "合成のビルドの出力\n合成の結果\n", out)
			assert.Equal(t, []string{built, "marks --collect", "tool send --transcripts " + c.projects()}, c.called())
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("Claudeの記録の置き場が無ければ、渡さない", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			require.NoError(t, os.Remove(c.projects()))

			_, code := c.send()

			assert.Zero(t, code)
			assert.Equal(t, "tool send", c.called()[2])
		})

		t.Run("送る予定を見るだけなら、残った打刻を移さない", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			_, code := c.send("--dry-run")

			assert.Zero(t, code)
			assert.Equal(t, []string{built, "tool send --dry-run --transcripts " + c.projects()}, c.called())
		})

		t.Run("要約しない指定を、送出と送り直しの両方に渡す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			_, code := c.send("--no-summary")
			assert.Zero(t, code)

			_, code = c.send("--retry-unconfirmed", "w1", "--no-summary")
			assert.Zero(t, code)

			assert.Equal(t, []string{
				built, "marks --collect", "tool send --no-summary --transcripts " + c.projects(),
				built, "marks --collect", "tool send --retry-unconfirmed w1 --no-summary --transcripts " + c.projects(),
			}, c.called())
		})

		t.Run("要約だけを見る指定なら、窓とセッションだけを渡す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			_, code := c.send("--preview-summary", "w1", "s1")

			assert.Zero(t, code)
			assert.Equal(t, []string{built, "tool send --preview-summary w1 s1"}, c.called())
		})

		t.Run("vendorが古ければ、モジュールのキャッシュからビルドする", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.stale", "")

			_, code := c.send("--dry-run")

			assert.Zero(t, code)
			assert.Equal(t, []string{built, rebuilt, "tool send --dry-run --transcripts " + c.projects()}, c.called())
		})

		t.Run("別のリポジトリを指すGitの環境変数があっても、このcheckoutを使う", func(t *testing.T) {
			t.Parallel()

			c, other := newCheckout(t), newCheckout(t)
			c.environ = []string{
				"GIT_DIR=" + filepath.Join(other.dir, ".git"),
				"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url.https://github.com/other/.insteadOf", "GIT_CONFIG_VALUE_0=https://github.com/",
			}

			_, code := c.send("--hook")

			assert.Zero(t, code)
			c.waitForLog("合成の結果")
			assert.Equal(t, built, c.called()[0])
			assert.Empty(t, other.log())
		})

		t.Run("フックからは、ビルドも待たずに何も出さずに終わり、送った結果をログに残す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.blocked", "")
			t.Cleanup(func() { _ = os.Remove(c.calls + ".blocked") })

			out, code := c.send("--hook")

			assert.Zero(t, code)
			assert.Empty(t, out)
			assert.Empty(t, c.log())
			require.NoError(t, os.Remove(c.calls+".blocked"))
			c.waitForLog("合成の結果")
			assert.Equal(t, []string{built, "marks --collect", "tool send --transcripts " + c.projects()}, c.called())
		})

		t.Run("フックのログは、新しい200行だけを残して書き足す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			var old strings.Builder
			for i := range 300 {
				old.WriteString("前の行 " + strconv.Itoa(i) + "\n")
			}

			put(t, c.dir, ".git/gbp-closed-loop/send.log", old.String())

			_, code := c.send("--hook")
			assert.Zero(t, code)
			c.waitForLog("合成の結果")

			log := c.log()
			assert.True(t, strings.HasPrefix(log, "前の行 100\n"))
			assert.Contains(t, log, "前の行 299\n")
			assert.Equal(t, 202, strings.Count(log, "\n"))
			assert.NotContains(t, log, "合成のビルド")
		})

		t.Run("ログがリンクなら、リンク先に触れず、本人だけが読めるファイルに替える", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "outside", "前の行\n")
			put(t, c.dir, ".git/gbp-closed-loop/marks/w1/openedAt", "100\n")
			require.NoError(t, os.Symlink(filepath.Join(c.home, "outside"), c.logFile()))

			_, code := c.send("--hook")
			assert.Zero(t, code)
			c.waitForLog("合成の結果")

			assert.Equal(t, "前の行\n", c.optional(filepath.Join(c.home, "outside")))
			assert.NotContains(t, c.log(), "前の行")

			info, err := os.Lstat(c.logFile())
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode())
		})

		t.Run("ログがディレクトリへのリンクでも、リンク先に何も置かない", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			outside := t.TempDir()
			put(t, c.dir, ".git/gbp-closed-loop/marks/w1/openedAt", "100\n")
			require.NoError(t, os.Symlink(outside, c.logFile()))

			_, code := c.send("--hook")
			assert.Zero(t, code)
			eventually(t, func() bool {
				info, err := os.Lstat(c.logFile())

				return err == nil && info.Mode().IsRegular()
			}, "ログがファイルにならない")

			assert.Contains(t, c.log(), "合成の結果\n")
			assert.Empty(t, names(t, outside))
		})

		t.Run("ログの場所にディレクトリがあっても、ログを諦めて送る", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			require.NoError(t, os.MkdirAll(c.logFile(), 0o700))

			_, code := c.send("--hook")

			assert.Zero(t, code)
			eventually(t, func() bool { return len(c.called()) == 3 && len(names(t, c.temp)) == 0 }, "送らないか、作業場所が残っている")
			assert.Equal(t, "tool send --transcripts "+c.projects(), c.called()[2])
			assert.Empty(t, names(t, c.logFile()))
			assert.Equal(t, []string{"send.log"}, names(t, filepath.Dir(c.logFile())))
		})

		t.Run("実物の打刻と送出の道具をつなぎ、残した打刻からこのcheckoutのoriginへ起票して索引に残す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			c.useRealTools()

			rewrite := filepath.Join(c.home, "gitconfig")
			put(t, c.home, "gitconfig", "[url \"git@github.com:elsewhere/\"]\n\tinsteadOf = git@github.com:example/\n")
			c.environ = append(c.environ, "GIT_CONFIG_GLOBAL="+rewrite)

			staged := "tmp/closed-loop/staged/session.codex." + sessionID
			from := base + rollout + "\n" + c.dir + "\n"
			put(t, c.dir, staged+"/100.openedAt.1", from)
			put(t, c.dir, staged+"/120.implStartedAt.1", from)

			collect := external(t.Context(), "sh", filepath.Join(c.dir, marksScript), "--collect")
			collect.Env = c.command().Env
			require.NoError(t, collect.Run())

			record := external(t.Context(), "sh", filepath.Join(c.dir, marksScript), "--feedback-note")
			record.Env = c.command().Env
			record.Env = append(record.Env, "CODEX_SESSION_ID="+sessionID)
			record.Stdin = strings.NewReader("kind: tooling\n## Evidence\n復元チェックが失敗しました\n## Suggested Improvement\n復元手順を追加する")
			require.NoError(t, record.Run())

			put(t, c.dir, staged+"/200.closedAt.1", from)

			_, code := c.send("--hook")
			assert.Zero(t, code)
			c.waitForLog("送出 1 件")

			assert.Contains(t, c.called(), "target github.com/example/feedback")
			assert.Contains(t, c.called(), "gh issue create")
			assert.Contains(t, c.optional(filepath.Join(filepath.Dir(c.logFile()), "index.json")), "321")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ビルドできなければ、そう示し、打刻も移さずに失敗する", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.broken", "")

			out, code := c.send()

			assert.Equal(t, 1, code)
			assert.Contains(t, out, "合成のビルドの出力\n合成のビルドの誤り\n送出の道具をビルドできません\n")
			assert.Equal(t, []string{built, rebuilt}, c.called())
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("フックからビルドできなくても0で終わり、ログには、goの出力を載せずに失敗だけを残す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.broken", "")

			out, code := c.send("--hook")

			assert.Zero(t, code)
			assert.Empty(t, out)
			c.waitForLog("送出の道具を用意できません。make closed-loop-send で理由を確かめてください")
			assert.NotContains(t, c.log(), "合成のビルド")
			assert.Equal(t, []string{built, rebuilt}, c.called())
		})

		t.Run("goが無ければ、そう示して失敗する", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			require.NoError(t, os.Remove(filepath.Join(c.bin, "go")))

			out, code := c.send("--dry-run")

			assert.Equal(t, 1, code)
			assert.Contains(t, out, "go が見つかりません")
			assert.Empty(t, c.called())
		})

		t.Run("ghが無ければ、フックからは何もしない", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			require.NoError(t, os.Remove(filepath.Join(c.bin, "gh")))

			_, code := c.send("--hook")

			assert.Zero(t, code)
			assert.Never(t, func() bool {
				_, err := os.Stat(c.calls)

				return err == nil
			}, 300*time.Millisecond, waitStep)
		})

		t.Run("道具の終了コードをそのまま返す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.failing", "")

			_, code := c.send()

			assert.Equal(t, 7, code)
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("スクリプトだけに終了の信号が届いても、道具を止めてから、作業場所を片付けて終わる", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.sending", "")

			cmd := c.command()
			require.NoError(t, cmd.Start())
			eventually(t, func() bool { return len(c.called()) == 3 }, "道具が動かない")
			require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))

			require.Error(t, cmd.Wait())
			assert.Equal(t, 143, cmd.ProcessState.ExitCode())
			assert.Equal(t, "tool stopped", c.called()[3])
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("道具の番号を控える前に終了の信号が届いても、道具を止めてから、作業場所を片付けて終わる", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.sending", "")
			c.signalBeforeChildIsKnown()

			cmd := c.command()

			require.Error(t, cmd.Run())
			assert.Equal(t, 143, cmd.ProcessState.ExitCode())
			require.Len(t, c.called(), 4)
			assert.Equal(t, "tool stopped", c.called()[3])
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("決めた形でない引数を、何もせずに2で拒む", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			for _, args := range [][]string{
				{"--unknown"},
				{"--hook", "--dry-run"},
				{"--dry-run", "--no-summary"},
				{"--preview-summary", "w1"},
				{"--retry-unconfirmed"},
				{"--retry-unconfirmed", "w1", "--dry-run"},
			} {
				_, code := c.send(args...)
				assert.Equal(t, 2, code, args)
			}

			assert.Empty(t, c.called())
		})
	})
}

// send は、スクリプトを動かし、標準出力と標準エラーを合わせた文と、終了コードを返します。
func (c *checkout) send(args ...string) (string, int) {
	c.t.Helper()

	cmd := c.command(args...)

	out, err := cmd.CombinedOutput()
	require.NotErrorIs(c.t, err, osexec.ErrWaitDelay, "切り離した処理が出力の口を持ち続けている")
	require.NotNil(c.t, cmd.ProcessState)

	return string(out), cmd.ProcessState.ExitCode()
}

func (c *checkout) command(args ...string) *osexec.Cmd {
	ctx, cancel := context.WithTimeout(c.t.Context(), waitLimit)
	c.t.Cleanup(cancel)

	cmd := external(ctx, "sh", append([]string{filepath.Join(c.dir, sendScript)}, args...)...)
	cmd.Dir = c.dir
	cmd.WaitDelay = time.Second
	cmd.Env = append(isolatedGit(),
		"PATH="+c.bin, "HOME="+c.home, "TMPDIR="+c.temp, "CALLS="+c.calls, "GOROOT=/another/go")
	cmd.Env = append(cmd.Env, c.environ...)

	return cmd
}

// signalBeforeChildIsKnown は、道具が動き出してから番号を控えるまでの間に、スクリプトが自分へ信号を送るようにします。
func (c *checkout) signalBeforeChildIsKnown() {
	c.t.Helper()

	const known = "  child=$!\n"

	file := filepath.Join(c.dir, sendScript)
	script, err := os.ReadFile(file) //nolint:gosec // テスト内で組み立てた一時パス
	require.NoError(c.t, err)
	require.Equal(c.t, 1, strings.Count(string(script), known))

	wait := "  until case $(cat \"${CALLS}\") in *\"tool send\"*) true ;; *) false ;; esac; do sleep 0.1; done\n  kill -s TERM $$\n"
	put(c.t, filepath.Dir(file), filepath.Base(file), strings.Replace(string(script), known, wait+known, 1))
}

// useRealTools は、偽の打刻と go を実物に替えます。gh と claude は偽物のままです。
func (c *checkout) useRealTools() {
	c.t.Helper()

	marks, err := os.ReadFile(filepath.Join("../../..", marksScript))
	require.NoError(c.t, err)
	executable(c.t, filepath.Join(c.dir, marksScript), string(marks))

	compiler, err := osexec.LookPath("go")
	require.NoError(c.t, err)

	repository, err := filepath.Abs("../../..")
	require.NoError(c.t, err)

	settings, err := external(c.t.Context(), compiler, "env", "GOCACHE", "GOMODCACHE", "GOPROXY").Output()
	require.NoError(c.t, err)

	values := strings.Split(strings.TrimSpace(string(settings)), "\n")
	require.Len(c.t, values, 3)

	c.environ = []string{"GOCACHE=" + values[0], "GOMODCACHE=" + values[1], "GOPROXY=" + values[2], "CGO_ENABLED=0", "GOFLAGS=-buildvcs=false"}
	c.environ = append(c.environ, "PATH="+c.bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	require.NoError(c.t, os.Remove(filepath.Join(c.bin, "go")))
	executable(c.t, filepath.Join(c.bin, "go"), "#!/bin/sh\ncd '"+repository+"' && exec '"+compiler+"' \"$@\"\n")
	executable(c.t, filepath.Join(c.bin, "claude"), "#!/bin/sh\nexit 1\n")
	executable(c.t, filepath.Join(c.bin, "gh"), fakeGitHub)

	remote := external(c.t.Context(), "git", "-C", c.dir, "remote", "add", "origin", "git@github.com:example/feedback.git")
	remote.Env = gitEnvironment()
	require.NoError(c.t, remote.Run())
}

func (c *checkout) projects() string { return filepath.Join(c.home, ".claude", "projects") }

// called は、偽の道具の呼び出しを、呼ばれた順に返します。
func (c *checkout) called() []string {
	c.t.Helper()

	return strings.FieldsFunc(c.optional(c.calls), func(r rune) bool { return r == '\n' })
}

func (c *checkout) log() string {
	c.t.Helper()

	return c.optional(c.logFile())
}

func (c *checkout) logFile() string {
	return filepath.Join(c.dir, ".git", "gbp-closed-loop", "send.log")
}

// waitForLog は、切り離されて動くフックがログに line を出し、作業場所を片付けるまで待ちます。
func (c *checkout) waitForLog(line string) {
	c.t.Helper()

	eventually(c.t, func() bool { return strings.Contains(c.log(), line+"\n") }, "ログに出ない: "+line)
	eventually(c.t, func() bool { return len(names(c.t, c.temp)) == 0 }, "作業場所が残っている")
}

func (c *checkout) optional(file string) string {
	c.t.Helper()

	content, err := os.ReadFile(file) //nolint:gosec // テスト内で組み立てた一時パス
	if !os.IsNotExist(err) {
		require.NoError(c.t, err)
	}

	return string(content)
}

// eventually は、met が真になるまで待ちます。met の中の失敗でテストを止められるよう、別の goroutine では呼びません。
func eventually(t *testing.T, met func() bool, failure string) {
	t.Helper()

	for deadline := time.Now().Add(waitLimit); !met(); time.Sleep(waitStep) {
		require.True(t, time.Now().Before(deadline), failure)
	}
}

func newCheckout(t *testing.T) *checkout {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	script, err := os.ReadFile(filepath.Join("../../..", sendScript))
	require.NoError(t, err)

	c := &checkout{
		t: t, dir: filepath.Join(root, "main"), home: filepath.Join(root, "home"), temp: filepath.Join(root, "temp"),
		bin: toolbox(t, "sh", "cat", "chmod", "date", "dirname", "git", "mkdir", "mktemp", "mv", "rm", "sleep", "tail"),
	}
	c.calls = filepath.Join(c.home, "calls")

	require.NoError(t, os.MkdirAll(c.projects(), 0o700))
	require.NoError(t, os.Mkdir(c.temp, 0o700))
	put(t, c.dir, sendScript, string(script))
	executable(t, filepath.Join(c.dir, marksScript), fakeMarks)
	executable(t, filepath.Join(c.bin, "go"), fakeGo)
	executable(t, filepath.Join(c.bin, "gh"), "#!/bin/sh\n")

	initialize := external(t.Context(), "git", "init", "--template=", "-q", c.dir)
	initialize.Env = gitEnvironment()
	require.NoError(t, initialize.Run())

	return c
}

func executable(t *testing.T, file, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(file, []byte(content), 0o700)) //nolint:gosec // テストで実行するため
}

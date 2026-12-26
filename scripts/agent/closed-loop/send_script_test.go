package main

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
echo "go $1 $2 GOROOT=${GOROOT-unset}" >>"${CALLS}"
[ ! -e "${CALLS}.broken" ] || { echo "合成のビルドの誤り" >&2; exit 1; }
cat >"$4" <<'TOOL'
#!/bin/sh
echo "tool $*" >>"${CALLS}"
echo "合成の結果"
[ ! -e "${CALLS}.failing" ] || exit 7
TOOL
chmod +x "$4"
`
	fakeMarks = "#!/bin/sh\necho \"marks $*\" >>\"${CALLS}\"\n"
)

// checkout は、送出のスクリプトと、偽の go と打刻のスクリプトを置いた合成のリポジトリです。
type checkout struct {
	t                    *testing.T
	dir, home, temp, bin string
	calls                string
}

func Test_sendScript(t *testing.T) {
	t.Parallel()

	const built = "go build -mod=readonly GOROOT=unset"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ビルドし、残った打刻を移してから、Claudeの記録の置き場を渡して送る", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			out, code := c.send()

			assert.Zero(t, code)
			assert.Equal(t, "合成の結果\n", out)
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

		t.Run("フックからは、何も出さずにすぐ終わり、送った結果をログに残す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			out, code := c.send("--hook")

			assert.Zero(t, code)
			assert.Empty(t, out)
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
			assert.Contains(t, out, "合成のビルドの誤り\n送出の道具をビルドできません\n")
			assert.Equal(t, []string{built}, c.called())
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("フックからビルドできなくても0で終わり、理由をログに残す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.broken", "")

			out, code := c.send("--hook")

			assert.Zero(t, code)
			assert.Empty(t, out)
			c.waitForLog("送出の道具をビルドできません")
			assert.Equal(t, []string{built}, c.called())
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
			assert.Never(t, func() bool { return len(c.called()) > 0 }, 300*time.Millisecond, waitStep)
		})

		t.Run("道具の終了コードをそのまま返す", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)
			put(t, c.home, "calls.failing", "")

			_, code := c.send()

			assert.Equal(t, 7, code)
			assert.Empty(t, names(t, c.temp))
		})

		t.Run("決めた形でない引数を、何もせずに2で拒む", func(t *testing.T) {
			t.Parallel()

			c := newCheckout(t)

			for _, args := range [][]string{
				{"--unknown"}, {"--hook", "--dry-run"}, {"--dry-run", "--no-summary"}, {"--preview-summary", "w1"},
				{"--retry-unconfirmed"}, {"--retry-unconfirmed", "w1", "--dry-run"},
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

	cmd := osexec.CommandContext(c.t.Context(), "sh", append([]string{filepath.Join(c.dir, sendScript)}, args...)...)
	cmd.Dir = c.dir
	cmd.Env = append(isolatedGit(),
		"PATH="+c.bin, "HOME="+c.home, "TMPDIR="+c.temp, "CALLS="+c.calls, "GOROOT=/another/go")

	out, _ := cmd.CombinedOutput()
	require.NotNil(c.t, cmd.ProcessState)

	return string(out), cmd.ProcessState.ExitCode()
}

func (c *checkout) projects() string { return filepath.Join(c.home, ".claude", "projects") }

// called は、偽の道具の呼び出しを、呼ばれた順に返します。
func (c *checkout) called() []string {
	c.t.Helper()

	return strings.FieldsFunc(c.optional(c.calls), func(r rune) bool { return r == '\n' })
}

func (c *checkout) log() string {
	c.t.Helper()

	return c.optional(filepath.Join(c.dir, ".git", "gbp-closed-loop", "send.log"))
}

// waitForLog は、切り離されて動くフックがログに line を出し、作業場所を片付けるまで待ちます。
func (c *checkout) waitForLog(line string) {
	c.t.Helper()

	require.Eventually(c.t, func() bool { return strings.Contains(c.log(), line+"\n") }, waitLimit, waitStep)
	require.Eventually(c.t, func() bool { return len(names(c.t, c.temp)) == 0 }, waitLimit, waitStep, "作業場所が残っている")
}

func (c *checkout) optional(file string) string {
	c.t.Helper()

	content, err := os.ReadFile(file)
	if !os.IsNotExist(err) {
		require.NoError(c.t, err)
	}

	return string(content)
}

func newCheckout(t *testing.T) *checkout {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	script, err := os.ReadFile(filepath.Join("../../..", sendScript))
	require.NoError(t, err)

	c := &checkout{
		t: t, dir: filepath.Join(root, "main"), home: filepath.Join(root, "home"), temp: filepath.Join(root, "temp"),
		bin: toolbox(t, "sh", "cat", "chmod", "date", "dirname", "git", "mkdir", "mktemp", "rm", "tail", "wc"),
	}
	c.calls = filepath.Join(c.home, "calls")

	require.NoError(t, os.MkdirAll(c.projects(), 0o700))
	require.NoError(t, os.Mkdir(c.temp, 0o700))
	put(t, c.dir, sendScript, string(script))
	executable(t, filepath.Join(c.dir, marksScript), fakeMarks)
	executable(t, filepath.Join(c.bin, "go"), fakeGo)
	executable(t, filepath.Join(c.bin, "gh"), "#!/bin/sh\n")

	initialize := osexec.CommandContext(t.Context(), "git", "init", "--template=", "-q", c.dir)
	initialize.Env = gitEnvironment()
	require.NoError(t, initialize.Run())

	return c
}

func executable(t *testing.T, file, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(file, []byte(content), 0o700)) //nolint:gosec // テストで実行するため
}

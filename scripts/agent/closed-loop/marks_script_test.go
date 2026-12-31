package main

import (
	"cmp"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	marksScript = ".agents/closed-loop/marks.sh"
	sessionID   = "fixture-session"
	rollout     = "/fixture/sessions/a.jsonl"
	base        = "refs/heads/base\t-\n"
	branchA     = "refs/heads/feature/a\t-\n"
	branchB     = "refs/heads/feature/b\t-\n"
	windowLock  = ".rotate.flock"
	sessionLock = ".rotate.codex." + sessionID + ".flock"
)

// clone は、打刻のスクリプトを置いた合成のリポジトリです。
type clone struct {
	t *testing.T
	// root は clone の置き場で、dir は main worktree です。
	root, dir string
}

// session は、スクリプトを呼ぶセッションです。payload はフックの標準入力です。
type session struct {
	codex, claude, payload string
	openCode, compaction   string
}

// stamps は、窓の打刻です。無い打刻は空です。
type stamps struct {
	opened, plan, impl, closed string
}

func Test_marksScript(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("OpenCode の手動圧縮でだけ窓を切り替える", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			s := session{openCode: "ses_fixture"}
			c.marks(c.dir, s, "--hook", "session-start", "opencode")
			first := c.marks(c.dir, s, "--window")
			c.marks(c.dir, s, "implStartedAt")
			c.marks(c.dir, s, "--hook", "session-start", "opencode")
			s.compaction = "auto"
			c.marks(c.dir, s, "--hook", "pre-compact", "opencode")
			require.Equal(t, first, c.marks(c.dir, s, "--window"))
			assert.Equal(t, "ses_fixture\n", c.read(first, "opencodeSessionId"))
			assert.Regexp(t, `^\d+\n$`, c.read(first, "implStartedAt"))
			assert.Empty(t, c.read(first, "closedAt"))

			s.compaction = "manual"
			c.marks(c.dir, s, "--hook", "pre-compact", "opencode")
			second := c.marks(c.dir, s, "--window")
			require.NotEqual(t, first, second)
			assert.Regexp(t, `^\d+\n$`, c.read(first, "closedAt"))
			assert.Empty(t, c.read(second, "closedAt"))
			c.marks(c.dir, s, "--hook", "session-end", "opencode")
			assert.Regexp(t, `^\d+\n$`, c.read(second, "closedAt"))
		})

		t.Run("作業前の切替を数えず、作業中の枝の切替を、開いているどの窓にも記録する", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			byCodex, byClaude := session{codex: sessionID}, session{claude: sessionID}
			work := c.marks(c.dir, session{}, "--window")
			codex := c.marks(c.dir, byCodex, "--window")
			claude := c.marks(c.dir, byClaude, "--window")

			c.moveTo("feature/a")
			assert.Empty(t, c.read(work, "branchObservations"))

			c.marks(c.dir, session{}, "commitAt")
			c.marks(c.dir, byCodex, "implStartedAt")
			c.marks(c.dir, byClaude, "implStartedAt")
			c.moveTo("feature/b")
			c.moveTo("feature/a")

			head := c.git(c.dir, "rev-parse", "HEAD")
			assert.Equal(t, "refs/heads/feature/a\t"+head+"\n"+branchB+branchA, c.read(work, "branchObservations"))
			assert.Equal(t, branchA+branchB+branchA, c.read(codex, "branchObservations"))
			assert.Equal(t, branchA+branchB+branchA, c.read(claude, "branchObservations"))
		})

		t.Run("Codex が書いた所見をそのセッションの窓に保存する", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			codex := session{codex: sessionID}
			id := c.marks(c.dir, codex, "--window")
			worker := c.marks(c.dir, session{claude: sessionID}, "--window")
			codex.payload = "kind: tooling\n## Evidence\n再現ログの要旨\n"
			c.marks(c.dir, codex, "--feedback-note")

			assert.Equal(t, codex.payload, c.read(id, "feedbackNote"))
			assert.Empty(t, c.read(worker, "feedbackNote"))
		})

		t.Run("枝の無い状態を記録し、閉じた窓に次の切替を足さない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			s := session{claude: sessionID, payload: payload(t, "")}
			work := c.marks(c.dir, s, "--window")
			c.marks(c.dir, s, "implStartedAt")
			c.git(c.dir, "switch", "--quiet", "--detach", "HEAD")
			c.marks(c.dir, session{}, "--checkout")
			c.marks(c.dir, s, "--hook", "session-end")
			c.moveTo("feature/b")

			assert.Equal(t, base+"-\t-\n-\t-\n", c.read(work, "branchObservations"))
			assert.Equal(t, work, c.marks(c.dir, s, "--window"))
		})

		t.Run("セッションの無い窓はcheckoutごとに分け、他方の枝を記録しない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			work := c.marks(c.dir, session{}, "--window")
			c.marks(c.dir, session{}, "implStartedAt")

			linked := c.link()
			c.marks(linked, session{}, "--checkout")

			other := c.marks(linked, session{}, "--window")
			require.NotEqual(t, work, other)

			c.marks(linked, session{}, "implStartedAt")
			assert.Equal(t, base, c.read(work, "branchObservations"))
			assert.Equal(t, branchA, c.read(other, "branchObservations"))
		})

		t.Run("別のworktreeで作業したセッションは1つの窓にまとまり、閉じるときも作業した枝を記録する", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			s := session{claude: sessionID, payload: payload(t, "startup")}
			c.marks(c.dir, s, "--hook", "session-start")

			linked := c.link()
			c.marks(linked, s, "implStartedAt")

			work := c.marks(linked, s, "--window")
			assert.Equal(t, work, c.marks(c.dir, s, "--window"))

			c.git(c.dir, "switch", "--quiet", "feature/b")
			c.marks(c.dir, s, "--checkout")
			c.marks(c.dir, s, "--hook", "session-end")

			assert.Equal(t, branchA+branchA, c.read(work, "branchObservations"))
			assert.Equal(t, linked+"\n", c.read(work, "checkouts"))
			assert.NotEmpty(t, c.read(work, "closedAt"))
		})

		t.Run("作業したworktreeを消した後に閉じても、起動元の枝を混ぜない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			s := session{claude: sessionID, payload: payload(t, "")}
			linked := c.link()
			c.marks(linked, s, "implStartedAt")
			work := c.marks(linked, s, "--window")
			c.git(c.dir, "worktree", "remove", "--force", linked)
			c.marks(c.dir, s, "--hook", "session-end")

			assert.Equal(t, branchA, c.read(work, "branchObservations"))
			assert.NotEmpty(t, c.read(work, "closedAt"))
		})

		t.Run("打刻だけが書けなければcheckoutに残し、次に書けた打刻が同じ窓へ移す", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.marks(c.dir, codexSession(t, "startup"), "--hook", "session-start", "codex")

			s := codexSession(t, "")
			work := c.marks(c.dir, s, "--window")
			lock := filepath.Join(c.loop(), sessionLock)
			require.NoError(t, os.Remove(lock))
			require.NoError(t, os.Mkdir(lock, 0o700))
			c.marks(c.dir, s, "implStartedAt")

			assert.Empty(t, c.read(work, "implStartedAt"))
			assert.Regexp(t, `^openedAt \d+\nimplStartedAt \d+$`, c.marks(c.dir, s, "--list"))

			require.NoError(t, os.Remove(lock))
			c.marks(c.dir, s, "commitAt")

			assert.Regexp(t, `^\d+\n$`, c.read(work, "implStartedAt"))
			assert.Equal(t, 2, strings.Count(c.read(work, "branchObservations"), "\n"))
			assert.NoDirExists(t, c.staged())
		})

		t.Run("フックも書けなければ、窓の開始と終了も1つずつ残す", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			put(t, c.dir, ".git/gbp-closed-loop", "")
			c.marks(c.dir, codexSession(t, "startup"), "--hook", "session-start", "codex")
			c.marks(c.dir, codexSession(t, "resume"), "--hook", "session-start", "codex")
			c.marks(c.dir, codexSession(t, ""), "implStartedAt")
			c.marks(c.dir, codexSession(t, ""), "--hook", "session-end", "codex")

			left := names(t, c.staged())
			for i, name := range left {
				left[i] = strings.Split(name, ".")[1]
			}

			assert.ElementsMatch(t, []string{"closedAt", "implStartedAt", "openedAt"}, left)
		})

		t.Run("会話の場所だけが書けなくても、窓を閉じる", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("特権実行では権限を落としても書けるため、会話の場所を書けない状態を作れない")
			}

			c := newClone(t)
			c.marks(c.dir, codexSession(t, "startup"), "--hook", "session-start", "codex")

			work := names(t, filepath.Join(c.loop(), "marks"))[0]
			transcript := filepath.Join(c.loop(), "marks", work, "codexTranscript")
			require.NoError(t, os.Remove(transcript))
			require.NoError(t, os.Mkdir(transcript, 0o700))
			require.NoError(t, os.Chmod(transcript, 0o400))
			c.marks(c.dir, codexSession(t, ""), "--hook", "session-end", "codex")

			assert.Regexp(t, `^\d+\n$`, c.read(work, "closedAt"))
		})

		t.Run("窓の中に何も書けず消せもしなければ、終了をcheckoutに残す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("特権実行では権限を落としても書けるため、窓に入れない状態を作れない")
			}

			c := newClone(t)
			c.marks(c.dir, codexSession(t, "startup"), "--hook", "session-start", "codex")

			window := filepath.Join(c.loop(), "marks", c.marks(c.dir, codexSession(t, ""), "--window"))
			require.NoError(t, os.Rename(window, filepath.Join(c.root, "aside")))
			require.NoError(t, os.Mkdir(window, 0))
			c.marks(c.dir, codexSession(t, ""), "--hook", "session-end", "codex")

			left := names(t, c.staged())
			require.Len(t, left, 1)
			assert.Contains(t, left[0], ".closedAt.")
		})

		t.Run("フックの終了を窓に書けなければcheckoutに残し、書けるようになってから同じ窓へ移す", func(t *testing.T) {
			t.Parallel()
			assertClosesLater(t, "--hook", "session-end", "codex")
		})

		t.Run("終了の打刻を窓に書けなければcheckoutに残し、書けるようになってから同じ窓へ移す", func(t *testing.T) {
			t.Parallel()
			assertClosesLater(t, "closedAt")
		})

		t.Run("前の窓に終了を書けなくても次の窓を開き、書けるようになってから前の窓だけを閉じる", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.marks(c.dir, codexSession(t, "startup"), "--hook", "session-start", "codex")

			before := c.marks(c.dir, codexSession(t, ""), "--window")
			unblock := c.blockClosing(before)
			c.marks(c.dir, codexSession(t, "clear"), "--hook", "session-start", "codex")

			after := c.marks(c.dir, codexSession(t, ""), "--window")
			require.NotEqual(t, before, after)
			require.Len(t, names(t, c.staged()), 1)

			unblock()
			c.marks(c.dir, session{}, "--collect")

			assert.Regexp(t, `^\d+\n$`, c.read(before, "closedAt"))
			assert.Empty(t, c.read(after, "closedAt"))
			assert.NoDirExists(t, c.staged())
		})

		t.Run("残した開始と終了から窓を組み立てる", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			c.stage(120, "implStartedAt", c.dir)
			c.stage(200, "closedAt", c.dir)
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, []stamps{{opened: "100", impl: "120", closed: "200"}}, c.windows())

			work := names(t, filepath.Join(c.loop(), "marks"))[0]
			assert.Equal(t, sessionID+"\n", c.read(work, "codexSessionId"))
			assert.Equal(t, rollout+"\n", c.read(work, "codexTranscript"))
		})

		t.Run("残した時刻に開いていた窓へ移し、今の窓には入れない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			c.stage(200, "openedAt", c.dir)
			c.marks(c.dir, session{}, "--collect")
			c.stage(150, "implStartedAt", c.dir)
			c.stage(200, "planApprovedAt", c.dir)
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, []stamps{{opened: "100", impl: "150", closed: "200"}, {opened: "200", plan: "200"}}, c.windows())
		})

		t.Run("どの窓より前の打刻は、次の窓の開始で閉じた窓にまとめる", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(200, "openedAt", c.dir)
			c.marks(c.dir, session{}, "--collect")

			s := codexSession(t, "")
			current := c.marks(c.dir, s, "--window")
			c.stage(100, "planApprovedAt", c.dir)
			c.stage(120, "implStartedAt", c.dir)
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, []stamps{{opened: "100", plan: "100", impl: "120", closed: "200"}, {opened: "200"}}, c.windows())
			assert.Equal(t, current, c.marks(c.dir, s, "--window"))
		})

		t.Run("移した後に消せなかった打刻を、二重に数えない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)

			for range 2 {
				c.stage(100, "openedAt", c.dir)
				c.stage(200, "openedAt", c.dir)
				c.stage(220, "implStartedAt", c.dir)
				c.marks(c.dir, session{}, "--collect")
			}

			assert.Equal(t, []stamps{{opened: "100", closed: "200"}, {opened: "200", impl: "220"}}, c.windows())
		})

		t.Run("閉じた時点の枝を記録し、移した時点の枝を混ぜない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			c.stage(120, "implStartedAt", c.dir)
			c.stage(200, "closedAt", c.dir)
			c.git(c.dir, "switch", "--quiet", "feature/b")
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, base+base, c.read(names(t, filepath.Join(c.loop(), "marks"))[0], "branchObservations"))
		})

		t.Run("別のセッションの窓のロックには妨げられない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			s := session{claude: sessionID}
			work := c.marks(c.dir, s, "--window")
			release := c.hold(windowLock)

			c.marks(c.dir, s, "commitAt")
			release()

			assert.NotEmpty(t, c.read(work, "commitAt"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一時置き場がリンクなら、リンク先を読まず消さない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)

			area, outside := filepath.Dir(c.staged()), filepath.Join(c.dir, "outside")
			require.NoError(t, os.Rename(area, outside))
			require.NoError(t, os.Symlink(outside, area))
			c.marks(c.dir, session{}, "--collect")

			assert.Empty(t, c.windows())
			assert.Equal(t, []string{"100.openedAt.1"}, names(t, filepath.Join(outside, filepath.Base(c.staged()))))
		})

		t.Run("tmpを共有する別のcheckoutが置いた打刻は移さない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			c.stage(120, "implStartedAt", filepath.Join(c.root, "other-repository"))
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, []stamps{{opened: "100"}}, c.windows())
			assert.Equal(t, []string{"120.implStartedAt.1"}, names(t, c.staged()))
		})

		t.Run("セッションのIDとして読めない一時置きは移さない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			require.NoError(t, os.Rename(c.staged(), filepath.Join(filepath.Dir(c.staged()), "session.codex.a b")))
			c.marks(c.dir, session{}, "--collect")

			assert.NoDirExists(t, filepath.Join(c.loop(), "marks"))
		})

		t.Run("名前を確かめられないファイルとリンクは移さない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			c.stage(110, "unknown", c.dir)
			require.NoError(t, os.Symlink(filepath.Join(c.staged(), "110.unknown.1"), filepath.Join(c.staged(), "120.implStartedAt.1")))
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, []stamps{{opened: "100"}}, c.windows())
			assert.Equal(t, []string{"110.unknown.1", "120.implStartedAt.1"}, names(t, c.staged()))
		})

		t.Run("読めない一時置きは残し、ほかの打刻を移す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("特権実行では権限を落としても読めるため、読めない一時置きを作れない")
			}

			c := newClone(t)
			c.stage(100, "openedAt", c.dir)
			c.stage(120, "implStartedAt", c.dir)
			c.stage(200, "closedAt", c.dir)
			require.NoError(t, os.Chmod(filepath.Join(c.staged(), "120.implStartedAt.1"), 0))
			c.marks(c.dir, session{}, "--collect")

			assert.Equal(t, []stamps{{opened: "100", closed: "200"}}, c.windows())
			assert.Equal(t, []string{"120.implStartedAt.1"}, names(t, c.staged()))
		})

		t.Run("ロックが保持されている間の打刻は諦めて0で終わり、保持側が強制終了すれば打刻できる", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			work := c.marks(c.dir, session{}, "--window")
			release := c.hold(windowLock)

			c.marks(c.dir, session{}, "commitAt")
			assert.Empty(t, c.read(work, "commitAt"))

			release()
			c.marks(c.dir, session{}, "commitAt")
			assert.NotEmpty(t, c.read(work, "commitAt"))
		})

		t.Run("ロックのコマンドが無ければ、フックは理由を出して0で終わる", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			bin := toolbox(t, "sh", "dirname", "mkdir", "cat", "date", "git", "jq")

			var errOut strings.Builder

			cmd := external(t.Context(), "sh", filepath.Join(c.dir, marksScript), "--hook", "session-start")
			cmd.Dir, cmd.Env, cmd.Stderr = c.dir, append(isolatedGit(), "PATH="+bin), &errOut
			cmd.Stdin = strings.NewReader(payload(t, "startup"))

			require.NoError(t, cmd.Run())
			assert.Contains(t, errOut.String(), "flock も lockf も無い")
			assert.Empty(t, names(t, filepath.Join(c.loop(), "marks")))
		})
	})
}

// marks は、cwd の checkout のスクリプトを s として呼び、前後の空白を除いた標準出力を返します。
func (c *clone) marks(cwd string, s session, args ...string) string {
	c.t.Helper()

	cmd := external(c.t.Context(), "sh", append([]string{filepath.Join(cwd, marksScript)}, args...)...)
	cmd.Dir, cmd.Stdin = cwd, strings.NewReader(s.payload)
	cmd.Env = append(gitEnvironment(),
		"CODEX_SESSION_ID="+s.codex, "CODEX_THREAD_ID=", "GBP_CLAUDE_SESSION_ID="+s.claude, "CLAUDE_ENV_FILE=",
		"OPENCODE_SESSION_ID="+s.openCode, "GBP_OPENCODE_SESSION_ID="+s.openCode, "GBP_OPENCODE_COMPACTION_REASON="+s.compaction)

	out, err := cmd.Output()
	require.NoError(c.t, err)

	return strings.TrimSpace(string(out))
}

func (c *clone) git(dir string, args ...string) string {
	c.t.Helper()

	cmd := external(c.t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnvironment()

	out, err := cmd.CombinedOutput()
	require.NoError(c.t, err, string(out))

	return strings.TrimSpace(string(out))
}

// moveTo は、main worktree を branch に切り替え、フックと同じように知らせます。
func (c *clone) moveTo(branch string) {
	c.t.Helper()

	c.git(c.dir, "switch", "--quiet", branch)
	c.marks(c.dir, session{}, "--checkout")
}

// link は、feature/a の worktree を足します。
func (c *clone) link() string {
	c.t.Helper()

	linked := filepath.Join(c.root, "linked")
	c.git(c.dir, "worktree", "add", "--quiet", linked, "feature/a")

	return linked
}

func (c *clone) loop() string { return filepath.Join(c.dir, ".git", "gbp-closed-loop") }

func (c *clone) staged() string {
	return filepath.Join(c.dir, "tmp", "closed-loop", "staged", "session.codex."+sessionID)
}

// stage は、checkout の from が at に name を打刻して書けなかったときの、一時置きを作ります。
func (c *clone) stage(at int, name, from string) {
	c.t.Helper()

	put(c.t, c.staged(), strconv.Itoa(at)+"."+name+".1", base+rollout+"\n"+from+"\n")
}

// read は、窓の打刻のファイルを読みます。無ければ空です。
func (c *clone) read(window, name string) string {
	c.t.Helper()

	content, err := os.ReadFile(filepath.Join(c.loop(), "marks", window, name)) //nolint:gosec // テスト内で組み立てた一時パス
	if !os.IsNotExist(err) {
		require.NoError(c.t, err)
	}

	return string(content)
}

// blockClosing は、window に終了を書けなくします。返す関数は、書けるように戻します。
func (c *clone) blockClosing(window string) func() {
	c.t.Helper()

	blocker := filepath.Join(c.loop(), "marks", window, "closedAt")
	require.NoError(c.t, os.Mkdir(blocker, 0o700))

	return func() { require.NoError(c.t, os.Remove(blocker)) }
}

// windows は、すべての窓の打刻です。
func (c *clone) windows() []stamps {
	c.t.Helper()

	ids := names(c.t, filepath.Join(c.loop(), "marks"))
	windows := make([]stamps, 0, len(ids))

	for _, id := range ids {
		at := func(name string) string { return strings.TrimSpace(c.read(id, name)) }
		windows = append(windows, stamps{
			opened: at("openedAt"), plan: at("planApprovedAt"), impl: at("implStartedAt"), closed: at("closedAt"),
		})
	}

	slices.SortFunc(windows, func(a, b stamps) int { return cmp.Compare(a.opened, b.opened) })

	return windows
}

// hold は、別のプロセスに name のロックを持たせます。返す関数は、そのプロセスを強制終了します。
func (c *clone) hold(name string) func() {
	c.t.Helper()

	lock, err := os.OpenFile(filepath.Join(c.loop(), name), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // テスト内で組み立てた一時パス
	require.NoError(c.t, err)
	require.NoError(c.t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	holder := external(c.t.Context(), "sleep", "60")
	holder.ExtraFiles = []*os.File{lock}

	require.NoError(c.t, holder.Start())
	require.NoError(c.t, lock.Close())

	return func() {
		require.NoError(c.t, holder.Process.Kill())

		_ = holder.Wait()
	}
}

// assertClosesLater は、作業した窓に終了を書けない間の args の呼び出しが終了を 1 つ残し、
// 書けるようになった後の回収が、その時刻と枝を 1 度だけ窓へ移すことを確かめます。
func assertClosesLater(t *testing.T, args ...string) {
	t.Helper()

	c := newClone(t)
	c.marks(c.dir, codexSession(t, "startup"), "--hook", "session-start", "codex")
	c.marks(c.dir, codexSession(t, ""), "implStartedAt")

	work := c.marks(c.dir, codexSession(t, ""), "--window")
	unblock := c.blockClosing(work)
	c.marks(c.dir, codexSession(t, ""), args...)

	left := names(t, c.staged())
	require.Len(t, left, 1)
	require.Regexp(t, `^\d+\.closedAt\.\d+$`, left[0])

	c.marks(c.dir, session{}, "--collect")
	assert.Equal(t, left, names(t, c.staged()))

	unblock()
	c.marks(c.dir, session{}, "--collect")

	closedAt, _, _ := strings.Cut(left[0], ".")
	assert.Equal(t, closedAt+"\n", c.read(work, "closedAt"))
	assert.Equal(t, base+base, c.read(work, "branchObservations"))
	assert.NoDirExists(t, c.staged())
}

func newClone(t *testing.T) *clone {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	script, err := os.ReadFile(filepath.Join("../../..", marksScript))
	require.NoError(t, err)

	c := &clone{t: t, root: root, dir: filepath.Join(root, "main")}
	put(t, c.dir, marksScript, string(script))
	put(t, c.dir, ".gitignore", "/tmp/\n")
	c.git(c.dir, "init", "--template=", "-q", "--initial-branch=base")
	c.git(c.dir, "add", "--", ".")
	c.git(c.dir, "commit", "--quiet", "-m", "fixture")
	c.git(c.dir, "branch", "feature/a")
	c.git(c.dir, "branch", "feature/b")

	return c
}

func codexSession(t *testing.T, source string) session {
	t.Helper()

	return session{codex: sessionID, payload: payload(t, source)}
}

// payload は、フックの標準入力です。
func payload(t *testing.T, source string) string {
	t.Helper()

	content, err := json.Marshal(map[string]string{
		"session_id": sessionID, "source": source, "trigger": source, "transcript_path": rollout,
	})
	require.NoError(t, err)

	return string(content)
}

// isolatedGit は、手元の git の設定を読ませない環境変数です。
func isolatedGit() []string {
	return []string{
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
	}
}

func gitEnvironment() []string { return append(withoutGit(os.Environ()), isolatedGit()...) }

// toolbox は、commands だけを呼べる PATH を作ります。
func toolbox(t *testing.T, commands ...string) string {
	t.Helper()

	bin := t.TempDir()

	for _, command := range commands {
		file, err := osexec.LookPath(command)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(file, filepath.Join(bin, command)))
	}

	return bin
}

func names(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	found := make([]string, 0, len(entries))
	for _, entry := range entries {
		found = append(found, entry.Name())
	}

	return found
}

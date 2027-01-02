package window

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"go-boilerplate/scripts/agent/closed-loop/event"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// brokenFS は、broken のパスだけを読めない置き場です。
type brokenFS struct {
	fstest.MapFS

	broken string
}

func (f brokenFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == f.broken {
		return nil, fs.ErrPermission
	}

	return f.MapFS.ReadDir(name)
}

func (f brokenFS) ReadFile(name string) ([]byte, error) {
	if name == f.broken {
		return nil, fs.ErrPermission
	}

	return f.MapFS.ReadFile(name)
}

func file(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }

func marked(marks map[string][]int64) Window { return Window{ID: "w1", Marks: marks} }

func kindsOf(anomalies []Anomaly) []AnomalyKind {
	kinds := make([]AnomalyKind, 0, len(anomalies))
	for _, a := range anomalies {
		kinds = append(kinds, a.Kind)
	}

	return kinds
}

func TestCollect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓のディレクトリだけを、IDの順に組み立てる", func(t *testing.T) {
			t.Parallel()

			windows, err := Collect(fstest.MapFS{
				"w3/openedAt": file("3\n"), "w1/openedAt": file("1\n"), "w1/closedAt": file("5\n"), "w2/openedAt": file("2\n"), "stray": file(""),
			})

			require.NoError(t, err)
			assert.Equal(t, []Window{
				{ID: "w1", Marks: map[string][]int64{"openedAt": {1}, "closedAt": {5}}},
				{ID: "w2", Marks: map[string][]int64{"openedAt": {2}}},
				{ID: "w3", Marks: map[string][]int64{"openedAt": {3}}},
			}, windows)
		})

		t.Run("打刻するスクリプトが書ける名前を、過不足なく読む", func(t *testing.T) {
			t.Parallel()

			script, err := os.ReadFile("../../../../.agents/closed-loop/marks.sh")
			require.NoError(t, err)

			_, rest, found := strings.Cut(string(script), "\nKNOWN_MARKS='")
			require.True(t, found)

			names, _, _ := strings.Cut(rest, "'")
			assert.Equal(t, MarkOrder, strings.Fields(names))
		})

		t.Run("worker の明示マーカーと所見を同じ窓から読む", func(t *testing.T) {
			t.Parallel()
			windows, err := Collect(fstest.MapFS{
				"w1/openedAt": file("100\n"), "w1/worker": file(""), "w1/workerNote": file("所見\n"),
				"cluster-worker-2/openedAt": file("110\n"),
			})
			require.NoError(t, err)
			require.Len(t, windows, 2)
			assert.False(t, windows[0].Worker)
			assert.True(t, windows[1].Worker)
			assert.Equal(t, "所見\n", windows[1].WorkerNote)
		})

		t.Run("読めないファイルがあっても、同じ窓の残りとほかの窓は取り込む", func(t *testing.T) {
			t.Parallel()

			windows, err := Collect(brokenFS{
				MapFS:  fstest.MapFS{"w1/openedAt": file("100\n"), "w1/commitAt": file("150\n"), "w2/openedAt": file("200\n")},
				broken: "w1/commitAt",
			})

			require.NoError(t, err)
			assert.Equal(t, []Window{
				{ID: "w1", Marks: map[string][]int64{"openedAt": {100}}},
				{ID: "w2", Marks: map[string][]int64{"openedAt": {200}}},
			}, windows)
		})

		t.Run("FIFOがあっても、待たずに同じ窓の残りを取り込む", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "w1"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "w1", "openedAt"), []byte("100\n"), 0o600))
			require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "w1", "commitAt"), 0o600))

			windows, err := Collect(os.DirFS(dir))

			require.NoError(t, err)
			assert.Equal(t, []Window{{ID: "w1", Marks: map[string][]int64{"openedAt": {100}}}}, windows)
		})

		t.Run("置き場が無ければ0件とする", func(t *testing.T) {
			t.Parallel()

			windows, err := Collect(os.DirFS(filepath.Join(t.TempDir(), "missing")))

			require.NoError(t, err)
			assert.Empty(t, windows)
		})

		t.Run("窓が1つも無ければ0件とする", func(t *testing.T) {
			t.Parallel()

			windows, err := Collect(fstest.MapFS{})

			require.NoError(t, err)
			assert.Empty(t, windows)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場を読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := Collect(brokenFS{MapFS: fstest.MapFS{"w1/openedAt": file("1\n")}, broken: "."})

			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("窓のディレクトリを読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := Collect(brokenFS{MapFS: fstest.MapFS{"w1/openedAt": file("1\n")}, broken: "w1"})

			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_fromFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正準の順序にある打刻だけを取り込み、中身の無い打刻は持たない", func(t *testing.T) {
			t.Parallel()

			w := fromFiles("w1", map[string]string{"openedAt": "100\n", "bogusAt": "200\n", "commitAt": "\n\n", "closedAt": "300\n"})

			assert.Equal(t, Window{ID: "w1", Marks: map[string][]int64{"openedAt": {100}, "closedAt": {300}}}, w)
		})

		t.Run("ブランチの観測とセッションの識別子を取り込む", func(t *testing.T) {
			t.Parallel()

			w := fromFiles("w1", map[string]string{
				"branchObservations": "refs/heads/feature/a\t-\n", "codexSessionId": "c1\n", "claudeSessionId": "s1\n",
			})

			assert.Equal(t, Window{
				ID: "w1", Marks: map[string][]int64{}, Branch: "feature/a", CodexSessionID: new("c1"), ClaudeSessionID: new("s1"),
			}, w)
		})

		t.Run("Codexの記録のパスを取り込み、記録の無いCodexの窓は空文字で区別する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, new("/tmp/codex rollout.jsonl"),
				fromFiles("w1", map[string]string{"codexTranscript": "/tmp/codex rollout.jsonl\n"}).CodexTranscript)
			assert.Equal(t, new(""), fromFiles("w2", map[string]string{"codexTranscript": ""}).CodexTranscript)
			assert.Nil(t, fromFiles("w3", map[string]string{}).CodexTranscript)
		})
	})
}

func Test_trimmed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後の空白を除いて返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new("a b"), trimmed(map[string]string{"x": " a b\n"}, "x"))
		})

		t.Run("ファイルが無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, trimmed(map[string]string{}, "x"))
		})
	})
}

func Test_parseMarks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後から追記された古い打刻を、時刻順に並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int64{100, 200, 300}, parseMarks("300\n100\n200\n"))
		})

		t.Run("前後の空白を無視し、末尾に改行が無くても読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int64{100, 200}, parseMarks("  100  \n\t200"))
		})

		t.Run("空の内容は0件とする", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, parseMarks(""))
		})

		t.Run("数値でない行と小数を落とす", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int64{100, 200}, parseMarks("100\nnot-a-number\n150.5\n200\n"))
		})

		t.Run("0と負数を落とし、1は残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int64{1}, parseMarks("0\n-5\n1\n"))
		})
	})
}

func Test_observedBranch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じブランチの観測をまとめ、打刻したコミットだけを重複なく持つ", func(t *testing.T) {
			t.Parallel()

			sha := strings.Repeat("a", 40)

			branch, state, commits := observedBranch(
				"refs/heads/feature/a\t-\nrefs/heads/feature/a\t" + sha + "\nrefs/heads/feature/a\t" + sha + "\n",
			)

			assert.Equal(t, "feature/a", branch)
			assert.Empty(t, state)
			assert.Equal(t, []string{sha}, commits)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2つのブランチの観測は、1つに定まらないとする", func(t *testing.T) {
			t.Parallel()
			assertUndecided(t, BranchAmbiguous, "refs/heads/a\t-\nrefs/heads/b\t-\nrefs/heads/a\t-\n")
		})

		t.Run("ブランチの無い観測が混ざれば、1つに定まらないとする", func(t *testing.T) {
			t.Parallel()
			assertUndecided(t, BranchAmbiguous, "refs/heads/a\t-\n-\t-\n")
		})

		t.Run("ブランチの無い観測だけなら、観測できなかったとする", func(t *testing.T) {
			t.Parallel()
			assertUndecided(t, BranchMissing, "-\t-\n")
		})

		t.Run("空の観測は、観測できなかったとする", func(t *testing.T) {
			t.Parallel()
			assertUndecided(t, BranchMissing, "")
		})

		t.Run("不正な行があれば、観測できなかったとする", func(t *testing.T) {
			t.Parallel()
			assertUndecided(t, BranchMissing, "refs/heads/a\t-\n不正な行\n")
		})

		t.Run("字下げされた行は、不正な行とする", func(t *testing.T) {
			t.Parallel()
			assertUndecided(t, BranchMissing, " refs/heads/a\t-\n")
		})
	})
}

func assertUndecided(t *testing.T, want BranchState, observations string) {
	t.Helper()

	branch, state, commits := observedBranch(observations)

	assert.Empty(t, branch)
	assert.Equal(t, want, state)
	assert.Empty(t, commits)
}

func TestWindow_Client(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Codexの打刻が無い窓はClaudeの窓とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.Claude, Window{ClaudeSessionID: new("s1")}.Client())
		})

		t.Run("OpenCodeの識別子があればOpenCodeの窓とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.OpenCode, Window{OpenCodeSessionID: new("ses_fixture")}.Client())
		})

		t.Run("記録のパスだけでもCodexの窓とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.Codex, Window{CodexTranscript: new("/tmp/rollout.jsonl")}.Client())
		})

		t.Run("記録のパスが空文字でもCodexの窓とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.Codex, Window{CodexTranscript: new("")}.Client())
		})

		t.Run("Claudeの識別子と混在していてもCodexの窓とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.Codex, Window{CodexSessionID: new("c1"), ClaudeSessionID: new("s1")}.Client())
		})
	})
}

func TestWindow_At(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の打刻を返す", func(t *testing.T) {
			t.Parallel()

			at, ok := marked(map[string][]int64{"commitAt": {100, 200}}).At("commitAt")

			assert.True(t, ok)
			assert.Equal(t, int64(100), at)
		})

		t.Run("打刻が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := marked(nil).At("commitAt")

			assert.False(t, ok)
		})
	})
}

func TestWindow_Phases(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欠けた打刻を飛ばし、隣り合う打刻の最初の時刻で区間を張る", func(t *testing.T) {
			t.Parallel()

			w := marked(map[string][]int64{"openedAt": {100}, "implStartedAt": {150, 900}, "closedAt": {400}})

			assert.Equal(t, []Phase{
				{From: "openedAt", To: "implStartedAt", StartedAt: 100, EndedAt: 150, DurationSec: 50},
				{From: "implStartedAt", To: "closedAt", StartedAt: 150, EndedAt: 400, DurationSec: 250},
			}, w.Phases())
		})

		t.Run("時刻が前後していても、正準の順序のまま負の区間として残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []Phase{{From: "openedAt", To: "closedAt", StartedAt: 500, EndedAt: 100, DurationSec: -400}},
				marked(map[string][]int64{"openedAt": {500}, "closedAt": {100}}).Phases())
		})

		t.Run("すべての打刻が揃えば、開始から終了まで、同じ打刻を繰り返さずに区間を張る", func(t *testing.T) {
			t.Parallel()

			w := marked(map[string][]int64{
				"openedAt": {100}, "planApprovedAt": {101}, "implStartedAt": {103}, "commitAt": {106},
				"reviewStartedAt": {110}, "prOpenedAt": {115}, "mergedAt": {121}, "closedAt": {128},
			})

			assert.Equal(t, []Phase{
				{From: "openedAt", To: "planApprovedAt", StartedAt: 100, EndedAt: 101, DurationSec: 1},
				{From: "planApprovedAt", To: "implStartedAt", StartedAt: 101, EndedAt: 103, DurationSec: 2},
				{From: "implStartedAt", To: "commitAt", StartedAt: 103, EndedAt: 106, DurationSec: 3},
				{From: "commitAt", To: "reviewStartedAt", StartedAt: 106, EndedAt: 110, DurationSec: 4},
				{From: "reviewStartedAt", To: "prOpenedAt", StartedAt: 110, EndedAt: 115, DurationSec: 5},
				{From: "prOpenedAt", To: "mergedAt", StartedAt: 115, EndedAt: 121, DurationSec: 6},
				{From: "mergedAt", To: "closedAt", StartedAt: 121, EndedAt: 128, DurationSec: 7},
			}, w.Phases())
		})

		t.Run("打刻が1つだけなら、nilでない空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Phase{}, marked(map[string][]int64{"openedAt": {100}}).Phases())
		})
	})
}

func TestWindow_Anomalies(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始と終了が揃い時刻も順当なら、nilでない空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Anomaly{}, marked(map[string][]int64{"openedAt": {100}, "closedAt": {100}}).Anomalies())
		})

		t.Run("開始の打刻が無いことを報告する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []AnomalyKind{MissingOpen}, kindsOf(marked(map[string][]int64{"closedAt": {200}}).Anomalies()))
		})

		t.Run("終了の打刻が無いことを報告する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []AnomalyKind{Unclosed}, kindsOf(marked(map[string][]int64{"openedAt": {100}}).Anomalies()))
		})

		t.Run("時刻の前後を、打刻の名前と一緒に報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []Anomaly{{Kind: OutOfOrder, Detail: "openedAt が closedAt より後に打刻されている"}},
				marked(map[string][]int64{"openedAt": {500}, "closedAt": {100}}).Anomalies())
		})

		t.Run("打刻が1つも無ければ、開始と終了の両方を報告する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []AnomalyKind{MissingOpen, Unclosed}, kindsOf(marked(nil).Anomalies()))
		})
	})
}

func TestWindow_SubstantiveMarks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始と終了のほかの打刻を、正準の順序で返す", func(t *testing.T) {
			t.Parallel()

			w := marked(map[string][]int64{"openedAt": {100}, "reviewStartedAt": {200}, "implStartedAt": {300}, "closedAt": {400}})

			assert.Equal(t, []string{"implStartedAt", "reviewStartedAt"}, w.SubstantiveMarks())
		})

		t.Run("開始と終了しか無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, marked(map[string][]int64{"openedAt": {100}, "closedAt": {200}}).SubstantiveMarks())
		})
	})
}

func TestWindow_IsSubstantive(t *testing.T) {
	t.Parallel()

	bare := marked(map[string][]int64{"openedAt": {100}, "closedAt": {200}})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始と終了のほかの打刻があれば、活動が0でも送る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, marked(map[string][]int64{"commitAt": {150}}).IsSubstantive(&event.Facts{Prompts: new(0)}))
		})

		t.Run("発話だけがあれば送る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, bare.IsSubstantive(&event.Facts{Prompts: new(3)}))
		})

		t.Run("発話を観測できなくても、ツールの呼び出しがあれば送る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, bare.IsSubstantive(&event.Facts{ToolCalls: 5}))
		})

		t.Run("中断だけがあれば送る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, bare.IsSubstantive(&event.Facts{Prompts: new(0), Interrupts: 1}))
		})

		t.Run("ツールの失敗だけがあれば送る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, bare.IsSubstantive(&event.Facts{Prompts: new(0), ToolFailures: new(1)}))
		})

		t.Run("開いて閉じただけの窓は送らない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, bare.IsSubstantive(&event.Facts{Prompts: new(0), ToolFailures: new(0)}))
		})

		t.Run("活動を観測できなければ、打刻の無い窓は送らない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, bare.IsSubstantive(nil))
		})
	})
}

func TestWindow_TotalSec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始から終了までの秒数を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(int64(360)), marked(map[string][]int64{"openedAt": {100}, "closedAt": {460}}).TotalSec())
		})

		t.Run("終了が無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, marked(map[string][]int64{"openedAt": {100}}).TotalSec())
		})

		t.Run("開始が無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, marked(map[string][]int64{"closedAt": {100}}).TotalSec())
		})
	})
}

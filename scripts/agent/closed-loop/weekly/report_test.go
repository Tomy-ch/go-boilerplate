package weekly

import (
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/report"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testPeriod = report.Period{From: 1000, To: 2000}

func TestSummarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間の観測だけを数え、閉じ方と測り直しは期間より前の観測も使う", func(t *testing.T) {
			t.Parallel()

			before := observation(t, 1, 100, "feedback/skill")
			before.State, before.StateReason, before.ClosedAt = "closed", "completed", new(time.Unix(150, 0))

			got, err := Summarize(testPeriod, []Issue{
				before,
				observation(t, 2, 1000, "feedback/skill"),
				observation(t, 3, 2000, "feedback/skill"),
				observation(t, 4, 2001, "feedback/skill"),
			}, nil, noPulls(t))

			require.NoError(t, err)
			assert.Equal(t, testPeriod, got.Period)
			assert.Equal(t, 2, got.Issues)
			require.Len(t, got.Clusters, 1)
			assert.Equal(t, []int{2, 3}, got.Clusters[0].Issues)
			assert.Equal(t, 1, got.Closures.Completed)
			require.Len(t, got.Reevaluations, 1)
			assert.Equal(t, []int{2, 3}, got.Reevaluations[0].Recurred)
			require.Len(t, got.Windows, 2)
			assert.Equal(t, 2, got.Windows[0].Number)
		})

		t.Run("統合の完了日を着地にし、開き直しと重複を着地から除く", func(t *testing.T) {
			t.Parallel()

			folded := observation(t, 7, 100, "feedback/skill")
			folded.State, folded.StateReason, folded.ClosedAt = "closed", "duplicate", new(time.Unix(110, 0))
			landed := issueOf(t, newRow(100, "feedback/skill"))
			landed.Body = integrationBody(Concern{Sources: []int{7}})
			landed.State, landed.StateReason, landed.ClosedAt = "closed", "completed", new(time.Unix(200, 0))
			reopened, duplicated := landed, landed
			reopened.Number, reopened.State = 101, "open"
			duplicated.Number, duplicated.StateReason = 102, "duplicate"

			got, err := Summarize(testPeriod, []Issue{folded, observation(t, 8, 1500, "feedback/skill")},
				[]Issue{landed, reopened, duplicated}, noPulls(t))

			require.NoError(t, err)
			assert.Equal(t, Closures{Completed: 1, Incomparable: []int{}, Otherwise: map[string]int{"duplicate": 2}}, got.Closures)
			require.Len(t, got.Reevaluations, 1)
			assert.Equal(t, 100, got.Reevaluations[0].LandedIssue)
			assert.Equal(t, []int{8}, got.Reevaluations[0].Recurred)
		})

		t.Run("PRの時刻から、待ちが長い窓を挙げる", func(t *testing.T) {
			t.Parallel()

			item := observation(t, 1, 1500)
			item.Body = strings.Replace(
				item.Body,
				"client: claude",
				"client: claude\npr: 11\nphases:\n  - {from: openedAt, to: prOpenedAt, sec: 60}",
				1,
			)

			got, err := Summarize(testPeriod, []Issue{item}, nil, func() (map[int]PullRequest, error) {
				return map[int]PullRequest{11: {CreatedAt: 100, MergedAt: new(int64(200))}}, nil
			})

			require.NoError(t, err)
			assert.Equal(t, []int{1}, got.WaitDominated)
			assert.False(t, got.PullRequestsUnreadable)
		})

		t.Run("PRの時刻を読めなくても、理由を添えてほかの集計を返す", func(t *testing.T) {
			t.Parallel()

			item := observation(t, 1, 1500)
			item.Body = strings.Replace(item.Body, "client: claude", "client: claude\npr: 11", 1)
			cause := xerrors.New("pulls failed")

			got, err := Summarize(testPeriod, []Issue{item}, nil, func() (map[int]PullRequest, error) { return nil, cause })

			require.NoError(t, err)
			assert.Equal(t, 1, got.Issues)
			assert.True(t, got.PullRequestsUnreadable)
			require.ErrorIs(t, got.PullRequestsError, cause)
			assert.Nil(t, got.WaitDominated)
		})

		t.Run("観測を読めないIssueは、作られた時期と閉じた時期で別々に数える", func(t *testing.T) {
			t.Parallel()

			old, late, open := observation(t, 1, 100), observation(t, 2, 1500), observation(t, 3, 1500)
			old.Body, old.State, old.StateReason, old.ClosedAt = "手書き", "closed", "completed", new(time.Unix(200, 0))
			late.Body, late.State, late.StateReason, late.ClosedAt = "手書き", "closed", "completed", new(time.Unix(2001, 0))
			open.Body = "手書き"

			got, err := Summarize(testPeriod, []Issue{old, late, open}, nil, noPulls(t))

			require.NoError(t, err)
			assert.Zero(t, got.Issues)
			assert.Equal(t, 2, got.Unparsed)
			assert.Equal(t, 1, got.Closures.Unparsed)
			assert.Zero(t, got.Closures.Completed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測に理由の無い閉じたIssueがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Summarize(testPeriod, []Issue{{Number: 9, State: "closed"}}, nil, noPulls(t))

			require.ErrorIs(t, err, errNoReason)
		})

		t.Run("統合に理由の無い閉じたIssueがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Summarize(testPeriod, nil, []Issue{{Number: 9, State: "closed"}}, noPulls(t))

			require.ErrorIs(t, err, errNoReason)
		})
	})
}

func TestIssue_feedback(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測、分類、改善案を取り出す", func(t *testing.T) {
			t.Parallel()

			item := observation(t, 1, 100, "feedback/ci")
			item.Body += "\n## Suggested Improvement\n手順を直す"

			got, ok := item.feedback()

			require.True(t, ok)
			assert.Equal(t, feedback{
				number: 1, kinds: []issue.Kind{issue.KindCI},
				observation: issue.Observation{WindowID: "w1", Client: "claude", Phases: []issue.Phase{}},
				createdAt:   100, improvement: "手順を直す",
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測を読めなければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := Issue{Body: "手書き"}.feedback()

			assert.False(t, ok)
		})
	})
}

func Test_attachPulls(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測のPRの時刻を付け、一覧に無いPRは付けない", func(t *testing.T) {
			t.Parallel()

			items := []feedback{{observation: issue.Observation{PR: new(11)}}, {}, {observation: issue.Observation{PR: new(13)}}}

			require.NoError(t, attachPulls(items, func() (map[int]PullRequest, error) {
				return map[int]PullRequest{0: {CreatedAt: 1}, 11: {CreatedAt: 100}}, nil
			}))

			assert.Equal(t, &PullRequest{CreatedAt: 100}, items[0].pull)
			assert.Nil(t, items[1].pull)
			assert.Nil(t, items[2].pull)
		})

		t.Run("PRのある観測が無ければ、時刻を読まない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, attachPulls([]feedback{{}}, noPulls(t)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない理由を返す", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.New("pulls failed")

			err := attachPulls([]feedback{{observation: issue.Observation{PR: new(11)}}}, func() (map[int]PullRequest, error) { return nil, cause })

			require.ErrorIs(t, err, cause)
		})
	})
}

func Test_clusterKeys(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類ごとに1つの名前を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"tooling", "ci"}, clusterKeys([]issue.Kind{issue.KindTooling, issue.KindCI}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類が無ければunclassifiedにまとめる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{Unclassified}, clusterKeys(nil))
		})
	})
}

func Test_clusterByKind(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ分類をまとめ、失敗と中断を足して重みを掛ける", func(t *testing.T) {
			t.Parallel()

			got := clusterByKind([]feedback{struggled(2, 10, 2, issue.KindSkill), struggled(1, 5, 3, issue.KindSkill)})

			assert.Equal(t, []Cluster{{
				Key: "skill", Issues: []int{1, 2}, Frequency: 2, Impact: 15, HumanIntervention: 5, Recurrence: 1, IsRecurring: true,
				Score: 2*1 + 15*2 + 5*3 + 1*4,
			}}, got)
		})

		t.Run("分類が複数あるIssueは、それぞれで数える", func(t *testing.T) {
			t.Parallel()

			got := clusterByKind([]feedback{struggled(1, 3, 0, issue.KindSkill, issue.KindCI), struggled(2, 0, 0, issue.KindCI)})

			assert.Equal(t, []Cluster{
				{Key: "ci", Issues: []int{1, 2}, Frequency: 2, Impact: 3, Recurrence: 1, IsRecurring: true, Score: 12},
				{Key: "skill", Issues: []int{1}, Frequency: 1, Impact: 3, Score: 7},
			}, got)
		})

		t.Run("点が同じなら名前の順に並べる", func(t *testing.T) {
			t.Parallel()

			got := clusterByKind([]feedback{struggled(2, 0, 0, issue.KindSkill), struggled(1, 0, 0, issue.KindCI)})

			require.Len(t, got, 2)
			assert.Equal(t, []string{"ci", "skill"}, []string{got[0].Key, got[1].Key})
		})

		t.Run("点の高い分類を、名前の順に関わらず先に並べる", func(t *testing.T) {
			t.Parallel()

			got := clusterByKind([]feedback{struggled(1, 0, 0, issue.KindCI), struggled(2, 0, 9, issue.KindSkill)})

			require.Len(t, got, 2)
			assert.Equal(t, []string{"skill", "ci"}, []string{got[0].Key, got[1].Key})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類の無いIssueは、何件あっても反復とみなさない", func(t *testing.T) {
			t.Parallel()

			got := clusterByKind([]feedback{struggled(1, 1, 0), struggled(2, 0, 0)})

			assert.Equal(t, []Cluster{{Key: Unclassified, Issues: []int{1, 2}, Frequency: 2, Impact: 1, Score: 4}}, got)
		})

		t.Run("観測できていない項目は0とみなす", func(t *testing.T) {
			t.Parallel()

			got := clusterByKind([]feedback{{number: 1, kinds: []issue.Kind{issue.KindSkill}}})

			assert.Equal(t, []Cluster{{Key: "skill", Issues: []int{1}, Frequency: 1, Score: 1}}, got)
		})

		t.Run("Issueが無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Cluster{}, clusterByKind(nil))
		})
	})
}

func Test_waitDominated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ちが実装の時間を上回る窓を、番号の順に返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{2, 9}, waitDominated([]feedback{waited(9, 5000, 100), waited(2, 5000, 100)}))
		})

		t.Run("手元の打刻の待ちではなく、GitHubの待ちを使う", func(t *testing.T) {
			t.Parallel()

			item := waited(1, 50, 100)
			item.observation.Phases = append(item.observation.Phases, issue.Phase{From: "prOpenedAt", To: "mergedAt", Sec: 5000})

			assert.Equal(t, []int{}, waitDominated([]feedback{item}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ちが実装の時間以下なら入れない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{}, waitDominated([]feedback{waited(1, 100, 5000), waited(2, 100, 100)}))
		})

		t.Run("mergeされていなければ入れない", func(t *testing.T) {
			t.Parallel()

			item := waited(1, 0, 10)
			item.pull.MergedAt = nil

			assert.Equal(t, []int{}, waitDominated([]feedback{item}))
		})

		t.Run("PRを開くまでの作業の時間が分からなければ入れない", func(t *testing.T) {
			t.Parallel()

			item := waited(1, 1800, 0)
			item.observation.Phases = nil

			assert.Equal(t, []int{}, waitDominated([]feedback{item}))
		})
	})
}

func Test_workBeforePR(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PRを開くまでの区間だけを足す", func(t *testing.T) {
			t.Parallel()

			got, ok := workBeforePR([]issue.Phase{
				{From: "openedAt", To: "commitAt", Sec: 420},
				{From: "commitAt", To: "prOpenedAt", Sec: 180},
				{From: "prOpenedAt", To: "mergedAt", Sec: 1800},
			})

			assert.True(t, ok)
			assert.Equal(t, int64(600), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後した打刻を含む窓は比較できない", func(t *testing.T) {
			t.Parallel()

			got, ok := workBeforePR([]issue.Phase{
				{From: "openedAt", To: "commitAt", Sec: 20},
				{From: "commitAt", To: "reviewStartedAt", Sec: -10},
				{From: "reviewStartedAt", To: "prOpenedAt", Sec: 20},
			})

			assert.False(t, ok)
			assert.Zero(t, got)
		})

		t.Run("知らない打刻と逆向きの区間は数えない", func(t *testing.T) {
			t.Parallel()

			_, ok := workBeforePR([]issue.Phase{{From: "unknown", To: "commitAt", Sec: 1}, {From: "commitAt", To: "openedAt", Sec: 1}})

			assert.False(t, ok)
		})
	})
}

func TestReport_CountWorkers(t *testing.T) {
	t.Parallel()
	r := Report{Period: report.Period{From: 100, To: 200}}
	r.CountWorkers(map[string]issue.Observation{
		"w1": {ClosedAt: new(int64(150)), ToolCalls: new(2), ToolFailures: new(1), Interrupts: new(1)},
		"w2": {ClosedAt: new(int64(200))},
		"w3": {ClosedAt: new(int64(201)), ToolCalls: new(9)},
		"w4": {},
	})

	assert.Equal(t, &WorkerTotals{Windows: 2, Measured: 1, ToolCalls: 2, Failures: 1, Interrupts: 1}, r.Workers)
}

func Test_failureRate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しに対する失敗の割合を返す", func(t *testing.T) {
			t.Parallel()

			got := failureRate(issue.Observation{ToolCalls: new(200), ToolFailures: new(20)})

			require.NotNil(t, got)
			assert.InDelta(t, 0.1, *got, 1e-9)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しを観測できなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, failureRate(issue.Observation{ToolFailures: new(5)}))
		})

		t.Run("失敗を観測できなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, failureRate(issue.Observation{ToolCalls: new(5)}))
		})

		t.Run("呼び出しが0ならnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, failureRate(issue.Observation{ToolCalls: new(0), ToolFailures: new(0)}))
		})
	})
}

func Test_feedback_mergeWait(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成からmergeまでの秒数を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(int64(3600)), feedback{pull: &PullRequest{CreatedAt: 100, MergedAt: new(int64(3700))}}.mergeWait())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PRが分からなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, feedback{}.mergeWait())
		})

		t.Run("mergeされていなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, feedback{pull: &PullRequest{CreatedAt: 100}}.mergeWait())
		})

		t.Run("作成より前のmerge時刻ではnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, feedback{pull: &PullRequest{CreatedAt: 100, MergedAt: new(int64(99))}}.mergeWait())
		})
	})
}

func Test_feedback_window(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓の実測に写す", func(t *testing.T) {
			t.Parallel()

			got := feedback{
				number: 7, improvement: "手順を直す", pull: &PullRequest{CreatedAt: 100, MergedAt: new(int64(160))},
				observation: issue.Observation{Branch: "feature/x", PR: new(11), Interrupts: new(2), ToolCalls: new(4), ToolFailures: new(1)},
			}.window()

			assert.Equal(t, Window{
				Number: 7, Branch: "feature/x", PR: new(11), Interrupts: new(2), Improvement: "手順を直す",
				FailureRate: new(0.25), MergeWaitSec: new(int64(60)),
			}, got)
		})
	})
}

func Test_orZero(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値をそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, 3, orZero(new(3)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilは0とみなす", func(t *testing.T) {
			t.Parallel()
			assert.Zero(t, orZero(nil))
		})
	})
}

// observation は、createdAt に作られ、観測を読める Issue です。
func observation(t *testing.T, number int, createdAt int64, labels ...string) Issue {
	t.Helper()

	item := issueOf(t, newRow(number, labels...))
	item.Body = "```yaml closed-loop\nwindow_id: w1\nclient: claude\n```"
	item.CreatedAt = time.Unix(createdAt, 0)

	return item
}

func noPulls(t *testing.T) func() (map[int]PullRequest, error) {
	t.Helper()

	return func() (map[int]PullRequest, error) {
		t.Error("PR の無い観測で、PR の時刻を読んだ")

		return map[int]PullRequest{}, nil
	}
}

func struggled(number, failures, interrupts int, kinds ...issue.Kind) feedback {
	return feedback{number: number, kinds: kinds, observation: issue.Observation{ToolFailures: &failures, Interrupts: &interrupts}}
}

// waited は、PR を開くまでに work 秒、merge までに wait 秒かかった窓です。
func waited(number int, wait int64, work int) feedback {
	return feedback{
		number: number, pull: &PullRequest{CreatedAt: 1000, MergedAt: new(1000 + wait)},
		observation: issue.Observation{Phases: []issue.Phase{{From: "openedAt", To: "prOpenedAt", Sec: work}}},
	}
}

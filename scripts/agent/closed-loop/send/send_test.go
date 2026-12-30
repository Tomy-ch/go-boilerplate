package send

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testFinding = "kind: skill\n## Friction\n設定が失われます\n## Suggested Improvement\n保存手順を追加する\n## Evidence\n設定を復元するチェックが失敗しました"

// outside は、送出が触れる外側の代わりです。
type outside struct {
	out, errOut bytes.Buffer
	issues      []row
	// hidden なら、作った Issue が一覧に出ません。
	hidden        bool
	labels, pulls string
	// failed は、失敗させる gh の下位コマンドです。
	failed string
	// respond は、作成への応答です。
	respond func(number int) (string, error)
	// calls は、作成のほかの gh の呼び出しです。
	calls   []string
	created [][]string
}

// broken は、書き込めない出力先です。
type broken struct{}

func TestSender_Send(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい窓を起票し、対応を控え、試行を残さない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			require.NoError(t, s.Send(t.Context()))
			assert.Equal(t, []string{
				"issue",
				"create",
				"--repo",
				"github.com/team/app",
				"--title",
				"[feedback] feature/a (w1)",
				"--body",
				o.bodies()[0],
				"--label",
				"feedback",
			}, o.created[0])
			assert.Contains(t, o.bodies()[0], "\nbranch: feature/a\npr_state: missing\n")
			assert.Contains(t, o.bodies()[0], "\n## Suggested Improvement\n保存手順を追加する\n")
			assert.Equal(t, []entry{{WindowID: "w1", Branch: "feature/a", FeedbackIssue: new(321), UpdatedAt: 1000}}, entriesOf(t, s))
			assert.NoFileExists(t, state{records: s.Records}.attemptFile("w1"))
			assert.Equal(t, "送出 1 件\n", o.out.String())
		})

		t.Run("送った窓を、次の送出で二度作らない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			require.NoError(t, s.Send(t.Context()))
			require.NoError(t, s.Send(t.Context()))
			assert.Len(t, o.created, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成の応答を失えば試行を残して保留し、次の送出で既存のIssueと結び付ける", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.respond = func(int) (string, error) { return "", errCommand }

			require.NoError(t, s.Send(t.Context()))
			assert.FileExists(t, state{records: s.Records}.attemptFile("w1"))
			assert.NoFileExists(t, s.Records.Index)
			assert.Equal(t, "送出 0 件 / 作成結果未確定 1 件\n", o.out.String())

			require.NoError(t, s.Send(t.Context()))
			assert.Len(t, o.created, 1)
			assert.Equal(t, new(321), entriesOf(t, s)[0].FeedbackIssue)
			assert.NoFileExists(t, state{records: s.Records}.attemptFile("w1"))
		})

		t.Run("作成の結果が一覧に出るまでは、何度送っても作り直さない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.respond = func(int) (string, error) { return "", errCommand }
			o.hidden = true

			require.NoError(t, s.Send(t.Context()))
			require.NoError(t, s.Send(t.Context()))
			assert.Len(t, o.created, 1)
			assert.Contains(t, o.errOut.String(), "--retry-unconfirmed")
		})
	})
}

func TestSender_Retry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結果の分からない窓だけを、無いと確かめてから送り直す", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			mark(t, s, "w2", nil)
			require.NoError(t, state{records: s.Records}.saveAttempt(attempt{WindowID: "w1", Repository: testURL}))

			require.NoError(t, s.Retry(t.Context(), "w1"))
			assert.Len(t, o.created, 1)
			assert.Equal(t, []string{"w1"}, windowIDs(entriesOf(t, s)))
			assert.NoFileExists(t, state{records: s.Records}.attemptFile("w1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既に作られていれば、作らずに結び付ける", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.issues = []row{feedbackRow(23, "w1")}
			require.NoError(t, state{records: s.Records}.saveAttempt(attempt{WindowID: "w1", Repository: testURL}))

			require.NoError(t, s.Retry(t.Context(), "w1"))
			assert.Empty(t, o.created)
			assert.Equal(t, new(23), entriesOf(t, s)[0].FeedbackIssue)
		})

		t.Run("結果の分からない窓でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			require.ErrorIs(t, s.Retry(t.Context(), "w1"), errNotRetryable)
			assert.Empty(t, o.calls)
		})
	})
}

func TestSender_DryRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送る内容を出し、GitHubに接続せず、何も書かない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			require.NoError(t, s.DryRun())
			assert.Equal(t, "送出先 github.com/team/app\n--- [feedback] feature/a (w1)\nラベル: feedback\n"+
				Observer{Activity: activity(nil)}.observe(worked()).observation.Block()+"\n送出予定 1 件\n", o.out.String())
			assert.Empty(t, o.calls)
			assert.NoFileExists(t, s.Records.Index)
			assert.NoDirExists(t, s.Records.Attempts)
		})

		t.Run("結果の分からない窓と、索引にある窓を、送る予定に数えない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			mark(t, s, "w2", nil)
			seed(t, s, entry{WindowID: "w1"})
			require.NoError(t, state{records: s.Records}.saveAttempt(attempt{WindowID: "w2", Repository: testURL}))

			require.NoError(t, s.DryRun())
			assert.Equal(t, "送出先 github.com/team/app\n送出予定 0 件 / 作成結果未確定 2 件\n", o.out.String())
		})

		t.Run("公開できない計測値を出さず、保留と示す", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			mark(t, s, "w1", map[string]string{"branchObservations": "refs/heads/feature/" + secretName + "\t-\n"})

			require.NoError(t, s.DryRun())
			assert.Equal(t, "w1 は保留です。"+malformedReason+"\n", o.errOut.String())
			assert.NotContains(t, o.out.String(), secretName)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送出先を決められなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			s.Git = answering(t, nil)

			require.Error(t, s.DryRun())
			assert.Empty(t, o.out.String())
		})

		t.Run("索引を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			put(t, s.Records.Index, "{")
			require.ErrorIs(t, s.DryRun(), errIndex)
		})

		t.Run("結果を出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			s.Out = broken{}
			require.ErrorIs(t, s.DryRun(), errCommand)
		})
	})
}

func TestSender_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("旧い経路の保留を廃止して控え、GitHubには触れない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			seed(t, s, entry{WindowID: "w1", FeedbackIssue: new(321), ParentIssue: new(7), UpdatedAt: 1, CommentPending: true},
				entry{WindowID: "w2", UpdatedAt: 2, CommentPending: true})

			require.NoError(t, s.run(t.Context(), ""))
			assert.Empty(t, o.calls)
			assert.Equal(t, []entry{
				{WindowID: "w1", FeedbackIssue: new(321), ParentIssue: new(7), UpdatedAt: 1, CandidateComment: retired},
				{WindowID: "w2", UpdatedAt: 2, CandidateComment: retired},
			}, entriesOf(t, s))
			assert.Equal(t, "送出 0 件 / 旧コメント経路の廃止 2 件 / Issue 番号不明 1 件（要確認）\n", o.out.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("廃止を控えられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("特権実行では、書き込む権限を落としても書けてしまう")
			}

			s, o := newSender(t)
			seed(t, s, entry{WindowID: "w1", CommentPending: true})
			require.NoError(t, os.Chmod(s.Records.Dir, 0o500))       //nolint:gosec // 保存を失敗させるため権限を落とす
			t.Cleanup(func() { _ = os.Chmod(s.Records.Dir, 0o700) }) //nolint:gosec // 後片付けできるよう権限を戻す

			require.ErrorIs(t, s.run(t.Context(), ""), os.ErrPermission)
			assert.Empty(t, o.calls)
		})

		t.Run("計画を立てられなければ、GitHubに触れずに失敗する", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			put(t, s.Records.Index, "{")

			require.ErrorIs(t, s.run(t.Context(), ""), errIndex)
			assert.Empty(t, o.calls)
		})

		t.Run("送出に失敗すれば、件数を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.failed = "api"

			require.ErrorIs(t, s.run(t.Context(), ""), errCommand)
			assert.Empty(t, o.out.String())
		})

		t.Run("一覧を読めなければ、送ったことにせず、試行も残さない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.failed = "api"

			seed(t, s, entry{WindowID: "other", FeedbackIssue: new(7), UpdatedAt: 1})

			before, err := os.ReadFile(s.Records.Index)
			require.NoError(t, err)

			require.ErrorIs(t, s.run(t.Context(), ""), errCommand)

			after, err := os.ReadFile(s.Records.Index)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after))
			assert.Empty(t, o.created)
			assert.NoDirExists(t, s.Records.Attempts)
		})

		t.Run("結果を出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			s.Out = broken{}
			require.ErrorIs(t, s.run(t.Context(), ""), errCommand)
		})
	})
}

func TestSender_plan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残った試行、番号の無い窓、まだ無い窓を、この順に集める", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			mark(t, s, "w0", nil)
			seed(t, s, entry{WindowID: "w3"}, entry{WindowID: "w4", FeedbackIssue: new(5)})
			require.NoError(t, state{records: s.Records}.saveAttempt(attempt{WindowID: "w9", Repository: testURL}))

			got, err := s.plan("")

			require.NoError(t, err)
			assert.Equal(t, []string{"w9", "w3", "w0", "w1"}, jobIDs(got))
			assert.Nil(t, got.jobs[0].target)
			assert.NotNil(t, got.jobs[2].target)
			assert.Equal(t, map[string]attempt{"w9": {WindowID: "w9", Repository: testURL}}, got.attempts)
		})

		t.Run("送った窓と閉じていない窓を集めず、中身の無い窓を数える", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			mark(t, s, "w2", map[string]string{"implStartedAt": ""})
			mark(t, s, "w3", map[string]string{window.Closed: ""})
			seed(t, s, entry{WindowID: "w1", FeedbackIssue: new(5)})

			got, err := s.plan("")

			require.NoError(t, err)
			assert.Empty(t, got.jobs)
			assert.Equal(t, 1, got.skipped)
		})

		t.Run("窓を指定すれば、その窓だけを集め、旧い経路を廃止しない", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			mark(t, s, "w2", nil)
			seed(t, s, entry{WindowID: "w1"}, entry{WindowID: "w3", CommentPending: true})

			got, err := s.plan("w1")

			require.NoError(t, err)
			assert.Equal(t, []string{"w1"}, jobIDs(got))
			assert.False(t, got.migrated)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した窓が、結果の分からない窓でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			seed(t, s, entry{WindowID: "w1", FeedbackIssue: new(5)})
			require.NoError(t, state{records: s.Records}.saveAttempt(attempt{WindowID: "w1", Repository: testURL}))

			_, err := s.plan("w1")
			require.ErrorIs(t, err, errNotRetryable)

			_, err = s.plan("w2")
			require.ErrorIs(t, err, errNotRetryable)
		})

		t.Run("索引、試行、打刻のどれかを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			put(t, state{records: s.Records}.attemptFile("w1"), "{")

			_, err := s.plan("")
			require.ErrorIs(t, err, errAttempt)

			put(t, s.Records.Index, "{")

			_, err = s.plan("")
			require.ErrorIs(t, err, errIndex)

			s, _ = newSender(t)
			s.Records.Marks += "/w1/openedAt"

			_, err = s.plan("")
			require.Error(t, err)
		})
	})
}

func Test_plan_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初めての窓を末尾に足し、知っている窓は足さずに位置を返す", func(t *testing.T) {
			t.Parallel()

			p := plan{}

			assert.Equal(t, 0, p.add("w1"))
			assert.Equal(t, 1, p.add("w2"))
			assert.Equal(t, 0, p.add("w1"))
			assert.Equal(t, []string{"w1", "w2"}, jobIDs(p))
		})
	})
}

func Test_plan_restrict(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した窓だけを残す", func(t *testing.T) {
			t.Parallel()

			p := plan{jobs: []job{{windowID: "w1"}, {windowID: "w2"}}}

			require.NoError(t, p.restrict("w2"))
			assert.Equal(t, []string{"w2"}, jobIDs(p))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送り終えた窓なら失敗する", func(t *testing.T) {
			t.Parallel()

			p := plan{
				jobs:  []job{{windowID: "w1"}},
				store: index{Entries: []entry{{WindowID: "w1", FeedbackIssue: new(7), UpdatedAt: 1}}},
			}

			require.ErrorIs(t, p.restrict("w1"), errNotRetryable)
		})

		t.Run("送るものに無い窓なら失敗する", func(t *testing.T) {
			t.Parallel()

			p := plan{jobs: []job{{windowID: "w1"}}}

			require.ErrorIs(t, p.restrict("w2"), errNotRetryable)
		})
	})
}

func Test_plan_observe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計測した窓を、既にある項目に入れる", func(t *testing.T) {
			t.Parallel()

			p := plan{jobs: []job{{windowID: "w1"}}}
			p.observe(worked(), Observer{Activity: activity(nil)})

			require.Len(t, p.jobs, 1)
			assert.Equal(t, int64(200), p.jobs[0].target.closedAt)
		})

		t.Run("送るに値しない窓は、足さずに数える", func(t *testing.T) {
			t.Parallel()

			p := plan{}
			p.observe(window.Window{ID: "w1", Marks: map[string][]int64{window.Closed: {200}}}, Observer{Activity: activity(nil)})

			assert.Empty(t, p.jobs)
			assert.Equal(t, 1, p.skipped)
		})
	})
}

func Test_plan_result(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0件の項目を省く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "送出 0 件\n", (&plan{}).result("送出", 0, 0))
		})

		t.Run("すべての件数を、決めた順に並べる", func(t *testing.T) {
			t.Parallel()

			p := &plan{skipped: 5, store: index{Entries: []entry{
				{CandidateComment: retired}, {CandidateComment: retired, FeedbackIssue: new(3)}, {FeedbackIssue: new(4)},
			}}}
			assert.Equal(t, "送出 1 件 / 作成結果未確定 2 件 / 旧コメント経路の廃止 2 件 / Issue 番号不明 1 件（要確認） / 中身が無く送らなかった窓 5 件\n",
				p.result("送出", 1, 2))
		})
	})
}

func TestSender_deliver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送る窓が無ければ、GitHubに触れない", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			done, held, err := s.deliver(t.Context(), plan{}, state{}, false)

			require.NoError(t, err)
			assert.Zero(t, done+held)
			assert.Empty(t, o.calls)
		})

		t.Run("閉じたIssueも含めて全件を読み、結び付けた数と保留の数を返す", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.issues = []row{feedbackRow(23, "w1")}

			done, held, err := s.deliver(t.Context(), plan{jobs: []job{{windowID: "w1"}, {windowID: "w2"}}}, state{records: s.Records}, false)

			require.NoError(t, err)
			assert.Equal(t, 1, done)
			assert.Equal(t, 1, held)
			assert.Equal(t, []string{
				"repo view github.com/team/app --json url",
				"api --hostname github.com --paginate --slurp repos/team/app/issues?state=all&per_page=100",
			}, o.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送出先か一覧を確かめられなければ、何も作らずに失敗する", func(t *testing.T) {
			t.Parallel()

			for _, kind := range []string{"repo", "api"} {
				s, o := newSender(t)
				o.failed = kind

				_, _, err := s.deliver(t.Context(), plan{jobs: []job{{windowID: "w1"}}}, state{records: s.Records}, true)

				require.Error(t, err)
				assert.Empty(t, o.created)
			}
		})

		t.Run("送出先か一覧の形が正しくなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, _ := newSender(t)
			s.GitHub = func(...string) (string, error) { return `{"url":"https://github.com/team"}`, nil }

			_, _, err := s.deliver(t.Context(), plan{jobs: []job{{windowID: "w1"}}}, state{records: s.Records}, true)
			require.ErrorIs(t, err, errRepository)

			s, o := newSender(t)
			o.issues = []row{{"number": 0}}

			_, _, err = s.deliver(t.Context(), plan{jobs: []job{{windowID: "w1"}}}, state{records: s.Records}, true)
			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("中断したら、残りの窓を送らずに失敗する", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.issues = []row{feedbackRow(23, "w1")}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, _, err := s.deliver(ctx, plan{jobs: []job{{windowID: "w1"}}}, state{records: s.Records}, false)

			require.ErrorIs(t, err, context.Canceled)
			assert.NoFileExists(t, s.Records.Index)
		})

		t.Run("結び付きを控えられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)
			o.issues = []row{feedbackRow(23, "w1")}
			require.NoError(t, os.MkdirAll(s.Records.Index, 0o700))

			_, _, err := s.deliver(t.Context(), plan{jobs: []job{{windowID: "w1"}}}, state{records: s.Records}, false)
			require.Error(t, err)
		})
	})
}

func Test_delivery_settle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号のある窓に残った試行を消す", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			d.store = index{Entries: []entry{{WindowID: "w1", FeedbackIssue: new(5)}}}
			attempted(t, d, testURL)

			got, err := d.settle(t.Context(), job{windowID: "w1"})

			require.NoError(t, err)
			assert.Equal(t, settled, got)
			assert.NoFileExists(t, d.state.attemptFile("w1"))
			assert.Empty(t, o.calls)
		})

		t.Run("旧い経路の窓は、試行を消さずに済んだものとする", func(t *testing.T) {
			t.Parallel()

			d, _ := newDelivery(t)
			d.store = index{Entries: []entry{{WindowID: "w1", CandidateComment: retired}}}
			attempted(t, d, testURL)

			got, err := d.settle(t.Context(), job{windowID: "w1"})

			require.NoError(t, err)
			assert.Equal(t, settled, got)
			assert.FileExists(t, d.state.attemptFile("w1"))
		})

		t.Run("既存のIssueが1つに決まれば、本文のブランチと親を控える", func(t *testing.T) {
			t.Parallel()

			d, _ := newDelivery(t)
			d.candidates = listing(t, feedbackRow(23, "w1"))
			attempted(t, d, testURL)

			got, err := d.settle(t.Context(), job{windowID: "w1"})

			require.NoError(t, err)
			assert.Equal(t, sent, got)
			assert.Equal(t, []entry{
				{WindowID: "w1", Branch: "feature/original", ParentIssue: new(4), FeedbackIssue: new(23), UpdatedAt: 1000},
			}, entriesOf(t, d.Sender))
			assert.NoFileExists(t, d.state.attemptFile("w1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリへの試行なら、照合も作成もせずに保留する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			d.retry = true
			d.candidates = listing(t, feedbackRow(23, "w1"))
			attempted(t, d, "https://github.com/team/other")

			assert.Equal(t, pending, settledAs(t, d, measured()))
			assert.Empty(t, o.created)
			assert.FileExists(t, d.state.attemptFile("w1"))
		})

		t.Run("既存のIssueを1つに決められなければ保留する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			d.candidates = listing(t, feedbackRow(23, "w1"), feedbackRow(24, "w1"))

			assert.Equal(t, pending, settledAs(t, d, measured()))
			assert.Empty(t, o.created)
		})

		t.Run("試行があれば、指定されない限り作らない", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			attempted(t, d, testURL)

			assert.Equal(t, pending, settledAs(t, d, measured()))
			assert.Empty(t, o.created)
		})

		t.Run("番号の無い控えがあれば、指定されない限り作らない", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			d.store = index{Entries: []entry{{WindowID: "w1"}}}

			assert.Equal(t, pending, settledAs(t, d, measured()))
			assert.Empty(t, o.created)
		})

		t.Run("窓の記録が無ければ、指定されても作らない", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			d.retry = true

			assert.Equal(t, pending, settledAs(t, d, nil))
			assert.Empty(t, o.created)
		})
	})
}

func Test_delivery_create(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要約の節と、リポジトリにある分類のラベルを添える", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			o.labels = `[{"name":"feedback"},{"name":"feedback/skill"}]`
			d.Model = replying("## Outcome\n要約できました\n" + strings.SplitN(testFinding, "\n", 2)[1] + "\n\nkinds: skill, ci")

			assert.Equal(t, sent, createdAs(t, d))
			assert.Contains(t, o.bodies()[0], "\nmodel_kinds: skill,ci\n")
			assert.Contains(t, o.bodies()[0], "\n## Outcome\n要約できました\n")
			assert.Equal(t, []string{"--label", "feedback", "--label", "feedback/skill"}, o.created[0][8:])
		})

		t.Run("作る前に試行を控え、PRを、送出先のリポジトリで探して載せる", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			o.pulls = `[{"number":17,"headRefName":"feature/a","isCrossRepository":false,"createdAt":"1970-01-01T00:02:50Z","closedAt":null}]`
			o.respond = func(number int) (string, error) {
				assert.FileExists(t, d.state.attemptFile("w1"))

				return issueURL(number), nil
			}

			assert.Equal(t, sent, createdAs(t, d))
			assert.Contains(t, o.bodies()[0], "\npr: 17\n")
			assert.Contains(t, o.calls[0], " --repo github.com/team/app")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計測値を公開できなければ、モデルもGitHubも呼ばずに保留する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			d.Model = silentModel(t)

			target := spoken()
			target.observation.Branch = "feature/" + secretName

			got, err := d.create(t.Context(), "w1", target)

			require.NoError(t, err)
			assert.Equal(t, pending, got)
			assert.Empty(t, o.calls)
			assert.Empty(t, o.created)
			assert.NoFileExists(t, d.state.attemptFile("w1"))
			assert.NotContains(t, o.errOut.String(), secretName)
		})

		t.Run("ラベルの一覧を読めなければ、試行を残さずに保留する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			o.failed = "label"
			d.Model = replying(strings.SplitN(testFinding, "\n", 2)[1] + "\n\nkinds: skill")

			assert.Equal(t, pending, createdAs(t, d))
			assert.Contains(t, o.errOut.String(), "分類ラベル")
			assert.NoFileExists(t, d.state.attemptFile("w1"))
			assert.Empty(t, o.created)
		})

		t.Run("別のリポジトリのURLか、ほかの窓に結び付いた番号が返れば、試行を残して保留する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			o.respond = func(int) (string, error) { return "https://github.com/team/other/issues/321", nil }

			assert.Equal(t, pending, createdAs(t, d))
			assert.FileExists(t, d.state.attemptFile("w1"))

			d, _ = newDelivery(t)
			d.store = index{Entries: []entry{{WindowID: "other", FeedbackIssue: new(321)}}}

			assert.Equal(t, pending, createdAs(t, d))
			assert.FileExists(t, d.state.attemptFile("w1"))
			assert.NoFileExists(t, d.Records.Index)
		})

		t.Run("試行を控えられなければ作らない", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			put(t, d.Records.Attempts, "")

			target := *measured()
			target.window.FeedbackNote = testFinding
			_, err := d.create(t.Context(), "w1", target)

			require.Error(t, err)
			assert.Empty(t, o.created)
		})

		t.Run("要約の間に中断すれば、試行を残さず、作らない", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			ctx, cancel := context.WithCancel(t.Context())
			d.Model = func(string) (string, error) {
				cancel()

				return "", errCommand
			}

			target := *measured()
			target.events = speaking().Activity(target.window).Events

			_, err := d.create(ctx, "w1", target)

			require.ErrorIs(t, err, context.Canceled)
			assert.NoFileExists(t, d.state.attemptFile("w1"))
			assert.Empty(t, o.created)
		})

		t.Run("作成の間に中断すれば、試行を残して失敗する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			ctx, cancel := context.WithCancel(t.Context())
			o.respond = func(int) (string, error) {
				cancel()

				return "", errCommand
			}

			target := *measured()
			target.window.FeedbackNote = testFinding
			_, err := d.create(ctx, "w1", target)

			require.ErrorIs(t, err, context.Canceled)
			assert.FileExists(t, d.state.attemptFile("w1"))
		})

		t.Run("対応を控えられなければ、試行を残して失敗する", func(t *testing.T) {
			t.Parallel()

			d, _ := newDelivery(t)
			require.NoError(t, os.MkdirAll(d.Records.Index, 0o700))

			target := *measured()
			target.window.FeedbackNote = testFinding
			_, err := d.create(t.Context(), "w1", target)

			require.Error(t, err)
			assert.FileExists(t, d.state.attemptFile("w1"))
		})
	})
}

func Test_delivery_summarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("モデルが無ければ、要約しないことを計測値に書く", func(t *testing.T) {
			t.Parallel()

			got, sections := (&delivery{}).summarize(*measured())

			assert.Equal(t, issue.SummaryDisabled, got.SummaryState)
			assert.Nil(t, sections)
		})

		t.Run("要約の分類と、落とした節の数を計測値に足す", func(t *testing.T) {
			t.Parallel()

			got, sections := (&delivery{Model: replying("## Outcome\nよい\n## Friction\n「違う、合成の作業記録です」\n\nkinds: ci")}).summarize(spoken())

			assert.Equal(t, map[string]string{"Outcome": "よい"}, sections)
			assert.Equal(t, []issue.Kind{issue.KindCI}, got.ModelKinds)
			assert.Equal(t, new(1), got.DroppedSections)
			assert.Empty(t, got.SummaryState)
		})

		t.Run("落とした節が無ければ、その数を書かない", func(t *testing.T) {
			t.Parallel()

			got, _ := (&delivery{Model: replying("## Outcome\nよい")}).summarize(spoken())
			assert.Nil(t, got.DroppedSections)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要約できなければ、理由を計測値に書く", func(t *testing.T) {
			t.Parallel()

			got, sections := (&delivery{Model: replying("")}).summarize(spoken())

			assert.Equal(t, issue.SummaryFailed, got.SummaryState)
			assert.Nil(t, sections)
		})

		t.Run("Codexの窓は、モデルを呼ばずに対象外とする", func(t *testing.T) {
			t.Parallel()

			target := spoken()
			target.observation.Client = "codex"

			got, _ := (&delivery{Model: silentModel(t)}).summarize(target)
			assert.Equal(t, issue.SummaryUnsupported, got.SummaryState)
		})
	})
}

func Test_delivery_labels(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類が無ければ、GitHubに触れない", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)

			got, err := d.labels(nil)

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.Empty(t, o.calls)
		})

		t.Run("リポジトリにあるラベルだけを、分類の順に返す", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			o.labels = `[{},{"name":"feedback/ci"},{"name":"feedback/skill"}]`

			got, err := d.labels([]issue.Kind{issue.KindSkill, issue.KindTooling, issue.KindCI})

			require.NoError(t, err)
			assert.Equal(t, []string{"feedback/skill", "feedback/ci"}, got)
			assert.Equal(t, []string{"label list --repo github.com/team/app --limit 1000 --json name"}, o.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を得られないか、形が違えば失敗する", func(t *testing.T) {
			t.Parallel()

			d, o := newDelivery(t)
			o.labels = "{}"

			_, err := d.labels([]issue.Kind{issue.KindSkill})
			require.Error(t, err)

			o.labels = "null"

			_, err = d.labels([]issue.Kind{issue.KindSkill})
			require.ErrorIs(t, err, errLabelList)

			o.failed = "label"

			_, err = d.labels([]issue.Kind{issue.KindSkill})
			require.ErrorIs(t, err, errCommand)
		})
	})
}

func Test_delivery_register(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("控えた親を、渡された親より優先して残す", func(t *testing.T) {
			t.Parallel()

			d, _ := newDelivery(t)
			d.store = index{Entries: []entry{{WindowID: "w1", Branch: "old", ParentIssue: new(7)}}}

			require.NoError(t, d.register("w1", 23, "new", new(4), false))
			assert.Equal(
				t,
				[]entry{{WindowID: "w1", Branch: "new", ParentIssue: new(7), FeedbackIssue: new(23), UpdatedAt: 1000}},
				entriesOf(t, d.Sender),
			)
			assert.True(t, d.store.holds(23))
		})

		t.Run("試行があったときだけ、試行を消す", func(t *testing.T) {
			t.Parallel()

			d, _ := newDelivery(t)
			attempted(t, d, testURL)

			require.NoError(t, d.register("w1", 23, "", nil, false))
			assert.FileExists(t, d.state.attemptFile("w1"))

			require.NoError(t, d.register("w1", 23, "", nil, true))
			assert.NoFileExists(t, d.state.attemptFile("w1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応を控えられなければ、試行を残して失敗する", func(t *testing.T) {
			t.Parallel()

			d, _ := newDelivery(t)
			attempted(t, d, testURL)
			require.NoError(t, os.MkdirAll(d.Records.Index, 0o700))

			require.Error(t, d.register("w1", 23, "", nil, true))
			assert.FileExists(t, d.state.attemptFile("w1"))
		})
	})
}

func TestSender_malformed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できる計測値なら、何も出さずに偽を返す", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			assert.False(t, s.malformed("w1", measured().observation))
			assert.Empty(t, o.errOut.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できなければ、理由を出して真を返す", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			assert.True(t, s.malformed("w1 memo", issue.Observation{WindowID: "w1 memo", Client: "claude"}))
			assert.Equal(t, "w1 memo は保留です。"+malformedReason+"\n", o.errOut.String())
		})
	})
}

func TestSender_hold(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("端末を操作しうる文字を伏せ、保留とする", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			assert.Equal(t, pending, s.hold("w\x1b[2J\n窓 1", "理由"))
			assert.Equal(t, "w?[2J?? 1 は保留です。理由\n", o.errOut.String())
		})

		t.Run("秘密情報らしき形を含むIDは、丸ごと伏せる", func(t *testing.T) {
			t.Parallel()

			s, o := newSender(t)

			assert.Equal(t, pending, s.hold("sk-abcdefghijklmnop0123", "理由"))
			assert.Equal(t, "ID を伏せた窓 は保留です。理由\n", o.errOut.String())
		})
	})
}

func (broken) Write([]byte) (int, error) { return 0, errCommand }

func (o *outside) gitHub(t *testing.T) func(args ...string) (string, error) {
	t.Helper()

	return func(args ...string) (string, error) {
		o.calls = append(o.calls, strings.Join(args, " "))

		if args[0] == o.failed {
			return "", errCommand
		}

		switch args[0] {
		case "repo":
			return `{"url":"` + testURL + `"}`, nil
		case "api":
			return pagesOf(t, []row{}, append([]row{}, o.issues...)), nil
		case "label":
			return o.labels, nil
		default:
			return o.pulls, nil
		}
	}
}

func (o *outside) create(args ...string) (string, error) {
	number := 321 + len(o.created)
	o.created = append(o.created, args)

	if !o.hidden {
		o.issues = append(o.issues, row{"number": number, "title": args[5], "body": args[7], "labels": []row{{"name": "feedback"}}})
	}

	return o.respond(number)
}

func (o *outside) bodies() []string {
	bodies := make([]string, 0, len(o.created))
	for _, args := range o.created {
		bodies = append(bodies, args[slices.Index(args, "--body")+1])
	}

	return bodies
}

func issueURL(number int) string { return testURL + "/issues/" + strconv.Itoa(number) + "\n" }

// newSender は、閉じた窓 w1 だけがあり、活動は読めない送出を作ります。
func newSender(t *testing.T) (Sender, *outside) {
	t.Helper()

	o := &outside{
		labels: "[]", pulls: "[]", respond: func(number int) (string, error) { return issueURL(number), nil },
	}
	s := Sender{
		Records:  window.RecordsIn(realDir(t)),
		Observer: Observer{Activity: activity(nil)},
		Git:      func(...string) (string, error) { return "git@github.com:team/app.git\n", nil },
		GitHub:   o.gitHub(t),
		Create:   o.create,
		Now:      time.Unix(1000, 0),
		Out:      &o.out,
		ErrOut:   &o.errOut,
	}
	mark(t, s, "w1", map[string]string{"feedbackNote": testFinding})

	return s, o
}

// mark は、閉じた窓の打刻を書きます。changes の値が空なら、その打刻を書きません。
func mark(t *testing.T, s Sender, windowID string, changes map[string]string) {
	t.Helper()

	files := map[string]string{
		window.Opened: "100", "implStartedAt": "150", window.Closed: "200", "branchObservations": "refs/heads/feature/a\t-\n",
	}
	maps.Copy(files, changes)

	for name, content := range files {
		if content != "" {
			put(t, filepath.Join(s.Records.Marks, windowID, name), content)
		}
	}
}

func seed(t *testing.T, s Sender, entries ...entry) {
	t.Helper()

	require.NoError(t, state{records: s.Records}.saveIndex(index{Entries: entries}))
}

func entriesOf(t *testing.T, s Sender) []entry {
	t.Helper()

	store, err := state{records: s.Records}.index()
	require.NoError(t, err)

	return store.Entries
}

func windowIDs(entries []entry) []string {
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.WindowID)
	}

	return ids
}

func jobIDs(p plan) []string {
	ids := make([]string, 0, len(p.jobs))
	for _, j := range p.jobs {
		ids = append(ids, j.windowID)
	}

	return ids
}

func newDelivery(t *testing.T) (*delivery, *outside) {
	t.Helper()

	s, o := newSender(t)

	return &delivery{
		Sender: s, state: state{records: s.Records}, repository: repository{url: testURL, host: "github.com", slug: "team/app"},
		attempts: map[string]attempt{},
	}, o
}

// attempted は、窓 w1 の試行を url へのものとして残します。
func attempted(t *testing.T, d *delivery, url string) {
	t.Helper()

	a := attempt{WindowID: "w1", Repository: url}
	d.attempts["w1"] = a
	require.NoError(t, d.state.saveAttempt(a))
}

// measured は、窓 w1 の計測値です。
func measured() *observed { return Observer{Activity: activity(nil)}.observe(worked()) }

// spoken は、是正の発話が 1 つある、窓 w1 の計測値です。
func spoken() observed { return *speaking().observe(worked()) }

func settledAs(t *testing.T, d *delivery, target *observed) outcome {
	t.Helper()

	got, err := d.settle(t.Context(), job{windowID: "w1", target: target})
	require.NoError(t, err)

	return got
}

func createdAs(t *testing.T, d *delivery) outcome {
	t.Helper()

	target := spoken()
	if d.Model == nil {
		target.window.FeedbackNote = testFinding
	}

	got, err := d.create(t.Context(), "w1", target)
	require.NoError(t, err)

	return got
}

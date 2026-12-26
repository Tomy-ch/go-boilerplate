package main

import (
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/weekly"

	"github.com/stretchr/testify/assert"
)

func Test_weeklyText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間と件数の後に、課題、閉じ方、測り直し、待ち、実測を順に出す", func(t *testing.T) {
			t.Parallel()

			got := weeklyText(weekly.Report{
				Period: weekOfReport, Issues: 1,
				Clusters:      []weekly.Cluster{{Key: "skill", Issues: []int{1}, Frequency: 1, Score: 1}},
				Closures:      weekly.Closures{Completed: 1},
				Reevaluations: []weekly.Reevaluation{{Kind: issue.KindSkill, LandedIssue: 1, LandedAt: weekOfReport.From, Due: true}},
				WaitDominated: []int{1},
				Windows:       []weekly.Window{{Number: 1}},
			})

			assert.Equal(t, `期間 2026-08-31 〜 2026-09-06 (JST)
Feedback Issue 1 件

検討課題（スコア降順）
  分類が複数ある Issue はそれぞれの行で数えるので、件数の合計は Issue の数を超えることがある
  [   1] skill  件数1 影響0 介入0 単発
         #1

閉じた Issue（集計終端まで）
  完了 1 件
  ほかの理由 0 件

測り直し（着地から 14 日後に判定する）
  skill  #1 を 2026-08-31 に完了 → 14 日の間の再発 なし / その後 なし
  効いたかを決めるのはここではない。保持 / 簡素化 / 撤回はレトロで決めること

待ち時間が実装時間を上回る窓: #1
  実装を速くしても縮まない。レビューとマージの経路を見ること

窓ごとの実測
  #1 -  失敗— 中断— 待ち—
`, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解析できなかった件数と、PRの時刻を読めなかったことを示す", func(t *testing.T) {
			t.Parallel()

			got := weeklyText(weekly.Report{Period: weekOfReport, Unparsed: 2, PullRequestsUnreadable: true})

			assert.Contains(t, got, "Feedback Issue 0 件（解析できず 2 件）\n")
			assert.Contains(t, got, "\nPR の時刻を読めなかったので、merge 待ちは分からない（理由は実行ログ）\n")
			assert.NotContains(t, got, "待ち時間が実装時間を上回る窓")
		})
	})
}

func Test_clustersText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改善案は、そのIssueが最初に出る課題にだけ、行ごとに番号を付けて出す", func(t *testing.T) {
			t.Parallel()

			got := clustersText(
				[]weekly.Cluster{
					{Key: "ci", Issues: []int{1, 2}, Frequency: 2, Impact: 3, HumanIntervention: 4, IsRecurring: true, Score: 1234},
					{Key: "skill", Issues: []int{1}, Frequency: 1, Score: 5},
				},
				[]weekly.Window{{Number: 1, Improvement: "手順を\n直す"}, {Number: 2, Improvement: "該当なし"}},
			)

			assert.Contains(t, got, `  [1234] ci  件数2 影響3 介入4 反復
         #1 #2
         #1 手順を
         #1 直す
  [   5] skill  件数1 影響0 介入0 単発
         #1
`)
		})

		t.Run("課題が無ければ何も出さない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, clustersText(nil, nil))
		})
	})
}

func Test_recurrenceText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("反復と単発を分ける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, " 反復", recurrenceText(weekly.Cluster{Key: "skill", IsRecurring: true}))
			assert.Equal(t, " 単発", recurrenceText(weekly.Cluster{Key: "skill"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類の無い課題には、どちらも付けない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, recurrenceText(weekly.Cluster{Key: weekly.Unclassified}))
		})
	})
}

func Test_closuresText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの理由は、合計と、名前の順の内訳を出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `
閉じた Issue（集計終端まで）
  完了 3 件
  ほかの理由 3 件（duplicate 2 / not_planned 1）
`, closuresText(weekly.Closures{Completed: 3, Otherwise: map[string]int{"not_planned": 1, "duplicate": 2}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("比べられない完了と、解析できなかった件数を示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `
閉じた Issue（集計終端まで）
  完了 3 件
    うち分類から比べられない 2 件 #4 #5
  ほかの理由 0 件
  解析できず、上の内訳に入れていない 1 件
`, closuresText(weekly.Closures{Completed: 3, Incomparable: []int{4, 5}, Unparsed: 1}))
		})
	})
}

func Test_reevaluationsText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間の内と後の再発を、番号で分けて出す", func(t *testing.T) {
			t.Parallel()

			got := reevaluationsText([]weekly.Reevaluation{{
				Kind: issue.KindCI, LandedIssue: 9, LandedAt: weekOfReport.From, Recurred: []int{10}, RecurredLater: []int{11, 12}, Due: true,
			}})

			assert.Contains(t, got, "  ci  #9 を 2026-08-31 に完了 → 14 日の間の再発 #10 / その後 #11 #12\n")
		})

		t.Run("着地が無ければ何も出さない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, reevaluationsText(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間の途中なら、判定できないと示す", func(t *testing.T) {
			t.Parallel()

			got := reevaluationsText([]weekly.Reevaluation{{Kind: issue.KindCI, LandedIssue: 9, LandedAt: weekOfReport.From}})

			assert.Contains(t, got, "→ 判定できない（期間の途中） 14 日の間の再発 なし / その後 なし\n")
		})
	})
}

func Test_measuredText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("割合と、分に丸めた待ちを出す", func(t *testing.T) {
			t.Parallel()

			got := measuredText(weekly.Window{
				Number: 7, Branch: "feature/x", PR: new(11), Interrupts: new(0), FailureRate: new(0.125), MergeWaitSec: new(int64(90)),
			}, false)

			assert.Equal(t, "  #7 feature/x  失敗12.5% 中断0 待ち2分\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測できなかった項目は、0ではなく不明と示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "  #7 -  失敗— 中断— 待ち—\n", measuredText(weekly.Window{Number: 7, PR: new(11)}, false))
		})

		t.Run("PRの時刻を読めなければ、PRのある窓だけ読めなかったと示す", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, measuredText(weekly.Window{PR: new(11)}, true), "待ち読めず")
			assert.Contains(t, measuredText(weekly.Window{}, true), "待ち—")
		})
	})
}

// weekOfReport は、2026-08-31（月）から 2026-09-06（日）までの JST の週です。
var weekOfReport = report.Period{From: 1788102000, To: 1788706799}

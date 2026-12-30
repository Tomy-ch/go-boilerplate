package main

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/weekly"
)

const unknown = "—"

// weeklyText は、週次の集計の報告です。
func weeklyText(r weekly.Report) string {
	var b strings.Builder

	fmt.Fprintf(&b, "期間 %s 〜 %s (JST)\n", report.FormatDay(r.Period.From), report.FormatDay(r.Period.To))
	fmt.Fprintf(&b, "Feedback Issue %d 件", r.Issues)

	if r.Unparsed > 0 {
		fmt.Fprintf(&b, "（解析できず %d 件）", r.Unparsed)
	}

	b.WriteString("\n")
	if w := r.Workers; w != nil {
		fmt.Fprintf(&b, "worker の観測 %d 件（ツール計測あり %d 件） ツール呼び出し %d 件 失敗 %d 件 中断 %d 件\n",
			w.Windows, w.Measured, w.ToolCalls, w.Failures, w.Interrupts)
	}
	b.WriteString(clustersText(r.Clusters, r.Windows))
	b.WriteString(closuresText(r.Closures))
	b.WriteString(reevaluationsText(r.Reevaluations))

	if r.PullRequestsUnreadable {
		b.WriteString("\nPR の時刻を読めなかったので、merge 待ちは分からない（理由は実行ログ）\n")
	} else if len(r.WaitDominated) > 0 {
		fmt.Fprintf(&b, "\n待ち時間が実装時間を上回る窓: %s\n", weekly.References(r.WaitDominated))
		b.WriteString("  実装を速くしても縮まない。レビューとマージの経路を見ること\n")
	}

	b.WriteString("\n窓ごとの実測\n")

	for _, w := range r.Windows {
		b.WriteString(measuredText(w, r.PullRequestsUnreadable))
	}

	return b.String()
}

// clustersText は、検討課題と、その根拠の改善案を返します。改善案は、その Issue が最初に出る課題にだけ付けます。
func clustersText(clusters []weekly.Cluster, windows []weekly.Window) string {
	if len(clusters) == 0 {
		return ""
	}

	var b strings.Builder

	b.WriteString("\n検討課題（スコア降順）\n")
	b.WriteString("  分類が複数ある Issue はそれぞれの行で数えるので、件数の合計は Issue の数を超えることがある\n")

	improvements := map[int]string{}
	for _, w := range windows {
		improvements[w.Number] = w.Improvement
	}

	for _, c := range clusters {
		fmt.Fprintf(&b, "  [%4d] %s  件数%d 影響%d 介入%d%s\n",
			c.Score, c.Key, c.Frequency, c.Impact, c.HumanIntervention, recurrenceText(c))
		fmt.Fprintf(&b, "         %s\n", weekly.References(c.Issues))

		for _, number := range c.Issues {
			improvement := improvements[number]
			delete(improvements, number)

			if !weekly.HasFinding(improvement) {
				continue
			}

			for line := range strings.SplitSeq(improvement, "\n") {
				fmt.Fprintf(&b, "         #%d %s\n", number, line)
			}
		}
	}

	return b.String()
}

func recurrenceText(c weekly.Cluster) string {
	switch {
	case c.Key == weekly.Unclassified:
		return ""
	case c.IsRecurring:
		return " 反復"
	default:
		return " 単発"
	}
}

func closuresText(c weekly.Closures) string {
	var b strings.Builder

	fmt.Fprintf(&b, "\n閉じた Issue（集計終端まで）\n  完了 %d 件\n", c.Completed)

	if len(c.Incomparable) > 0 {
		fmt.Fprintf(&b, "    うち分類から比べられない %d 件 %s\n", len(c.Incomparable), weekly.References(c.Incomparable))
	}

	total, reasons := 0, make([]string, 0, len(c.Otherwise))

	for _, reason := range slices.Sorted(maps.Keys(c.Otherwise)) {
		total += c.Otherwise[reason]
		reasons = append(reasons, reason+" "+strconv.Itoa(c.Otherwise[reason]))
	}

	fmt.Fprintf(&b, "  ほかの理由 %d 件", total)

	if len(reasons) > 0 {
		b.WriteString("（" + strings.Join(reasons, " / ") + "）")
	}

	b.WriteString("\n")

	if c.Unparsed > 0 {
		fmt.Fprintf(&b, "  解析できず、上の内訳に入れていない %d 件\n", c.Unparsed)
	}

	return b.String()
}

func reevaluationsText(reevaluations []weekly.Reevaluation) string {
	if len(reevaluations) == 0 {
		return ""
	}

	var b strings.Builder

	fmt.Fprintf(&b, "\n測り直し（着地から %d 日後に判定する）\n", weekly.ReevaluationDays)

	list := func(numbers []int) string {
		if len(numbers) == 0 {
			return "なし"
		}

		return weekly.References(numbers)
	}

	for _, r := range reevaluations {
		verdict := "判定できない（期間の途中） "
		if r.Due {
			verdict = ""
		}

		fmt.Fprintf(&b, "  %s  #%d を %s に完了 → %s%d 日の間の再発 %s / その後 %s\n",
			r.Kind, r.LandedIssue, report.FormatDay(r.LandedAt), verdict, weekly.ReevaluationDays, list(r.Recurred), list(r.RecurredLater))
	}

	b.WriteString("  効いたかを決めるのはここではない。保持 / 簡素化 / 撤回はレトロで決めること\n")

	return b.String()
}

func measuredText(w weekly.Window, pullRequestsUnreadable bool) string {
	branch, failures, interrupts, waited := "-", unknown, unknown, unknown

	if w.Branch != "" {
		branch = w.Branch
	}

	if w.FailureRate != nil {
		failures = percent(w.FailureRate) + "%"
	}

	if w.Interrupts != nil {
		interrupts = strconv.Itoa(*w.Interrupts)
	}

	switch {
	case pullRequestsUnreadable && w.PR != nil:
		waited = "読めず"
	case w.MergeWaitSec != nil:
		minutes := (time.Duration(*w.MergeWaitSec) * time.Second).Minutes()
		waited = strconv.Itoa(int(math.Round(minutes))) + "分"
	}

	return fmt.Sprintf("  #%d %s  失敗%s 中断%s 待ち%s\n", w.Number, branch, failures, interrupts, waited)
}

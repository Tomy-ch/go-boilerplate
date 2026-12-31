package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

const (
	unobserved = "観測できず"
	topSkills  = 8
	percentage = 100
	quarter    = 0.25
)

// windowJSON は、--json に出す 1 つの窓です。
type windowJSON struct {
	ID               string           `json:"id"`
	Client           event.Client     `json:"client,omitempty"`
	Phases           []window.Phase   `json:"phases"`
	TotalDurationSec *int64           `json:"totalDurationSec"`
	Anomalies        []window.Anomaly `json:"anomalies"`
}

// reportJSON は、--json の出力の全体です。
type reportJSON struct {
	report.Sessions

	Windows []windowJSON `json:"windows"`
}

// runReport は、窓とセッションの報告を out へ出します。
func runReport(ctx context.Context, opts reportOptions, env environment, out io.Writer) error {
	period, err := report.Resolve(opts.from, opts.to, env.now)
	if err != nil {
		return err
	}

	declared, err := declaredSkills(env.root)
	if err != nil {
		return err
	}

	commonDir, err := window.GitCommonDir(env.git(ctx))
	if err != nil {
		return err
	}

	windows, err := window.Collect(os.DirFS(window.RecordsIn(commonDir).Marks))
	if err != nil {
		return err
	}

	sessions := report.ReadSessions(opts.transcripts, opts.codex, period, declared)

	if opts.json {
		return writeJSON(out, sessions, windows)
	}

	_, err = io.WriteString(out, sessionsText(sessions, len(declared))+windowsText(windows))

	return err
}

func declaredSkills(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, ".claude", "skills"))
	if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return nil, xerrors.Wrap(err, "スキルの一覧を読めません")
	}

	var names []string

	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

func writeJSON(out io.Writer, sessions report.Sessions, windows []window.Window) error {
	body := reportJSON{Sessions: sessions, Windows: make([]windowJSON, 0, len(windows))}
	for _, w := range windows {
		body.Windows = append(body.Windows, windowJSON{
			ID: w.ID, Phases: w.Phases(), TotalDurationSec: w.TotalSec(), Anomalies: w.Anomalies(),
		})
		if w.Client() == event.OpenCode {
			body.Windows[len(body.Windows)-1].Client = event.OpenCode
		}
	}

	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")

	return enc.Encode(body)
}

// sessionsText は、期間とセッションの報告を返します。declared は、宣言されているスキルの数です。
func sessionsText(sessions report.Sessions, declared int) string {
	var b strings.Builder

	summary, inputs := sessions.Summary, sessions.Inputs
	fmt.Fprintf(&b, "期間 %s 〜 %s (JST)\n", report.FormatDay(summary.Period.From), report.FormatDay(summary.Period.To))
	b.WriteString(coverageText("claude", inputs.Claude))
	b.WriteString(coverageText("codex", inputs.Codex))

	missing := func(c report.Coverage) bool { return c.Status == report.Partial || c.Status == report.Failed }

	switch {
	case inputs.Claude.Status == report.NotProvided && inputs.Codex.Status == report.NotProvided:
		b.WriteString("セッション記録は渡されていません（--transcripts / --codex で指定する）\n")
	case summary.Sessions > 0:
		b.WriteString(activityText(summary, sessions.UncalledSkills != nil))
	case missing(inputs.Claude) || missing(inputs.Codex):
		b.WriteString("対象期間の活動を確認できません（入力に欠測あり）\n")
	default:
		b.WriteString("対象期間に観測されたセッションは 0 件です\n")
	}

	if sessions.UncalledSkills == nil {
		b.WriteString("  未使用スキル: 判定できず\n")
	} else if n := len(sessions.UncalledSkills); n > 0 {
		fmt.Fprintf(&b, "  この期間に呼ばれなかったスキル %d / %d\n", n, declared)
		fmt.Fprintf(&b, "    %s\n", strings.Join(sessions.UncalledSkills, " "))
		b.WriteString("    ※ 呼出ゼロだけでは削除の根拠にならない。skill-meta.yaml の Usage Class と併せて判断すること\n")
	}

	return b.String()
}

func coverageText(client string, c report.Coverage) string {
	label := map[report.Status]string{
		report.NotProvided: "指定なし", report.Complete: "取得完了", report.Partial: "一部欠測", report.Failed: "取得失敗",
	}[c.Status]

	return fmt.Sprintf("%s: %s（読取 %d 件、欠測ファイル %d 件、読取不能ディレクトリ %d 件）\n",
		client, label, c.FilesRead, c.FilesIncomplete, c.DirectoriesUnreadable)
}

// activityText は、期間の活動を返します。complete が偽なら、スキルの呼び出しに「観測分」と付けます。
func activityText(s report.Summary, complete bool) string {
	var b strings.Builder

	clients := make([]string, 0, len(s.ByClient))

	for _, client := range []event.Client{event.Claude, event.Codex} {
		if n := s.ByClient[client]; n > 0 {
			clients = append(clients, fmt.Sprintf("%q:%d", client, n))
		}
	}

	fmt.Fprintf(&b, "\nセッション %d 件 {%s}\n", s.Sessions, strings.Join(clients, ","))

	prompts := unobserved
	if s.Prompts != nil {
		prompts = strconv.Itoa(*s.Prompts)
	}

	fmt.Fprintf(&b, "  人の発話 %s / ツール呼出 %d / 中断 %d / compact %d\n", prompts, s.ToolCalls, s.Interrupts, s.Compactions)

	if s.ToolFailures == nil {
		b.WriteString("  ツール失敗: " + unobserved + "\n")
	} else {
		fmt.Fprintf(&b, "  ツール失敗 %d (%s%%)\n", *s.ToolFailures, percent(s.ToolFailureRate))
	}

	b.WriteString(skillCallsText(s.SkillCalls, complete))

	return b.String()
}

// percent は、割合を小数第 1 位までの百分率にします。nil は 0 とみなします。
func percent(rate *float64) string {
	value := 0.0
	if rate != nil {
		value = *rate * percentage
	}

	// 書式の丸めは偶数丸めなので、ちょうど .25 のときだけ四捨五入と食い違う。
	if _, frac := math.Modf(value); frac == quarter {
		value = math.Nextafter(value, math.Inf(1))
	}

	return fmt.Sprintf("%.1f", value)
}

func skillCallsText(calls event.SkillCalls, complete bool) string {
	if calls == nil {
		return "  スキル呼出: " + unobserved + "\n"
	}

	var b strings.Builder

	label, total := "スキル呼出（観測分）", 0
	if complete {
		label = "スキル呼出"
	}

	for _, call := range calls {
		total += call.Count
	}

	fmt.Fprintf(&b, "  %s %d 件 / %d 種\n", label, total, len(calls))

	top := slices.SortedStableFunc(slices.Values(calls), func(a, b event.SkillCall) int { return b.Count - a.Count })
	for _, call := range top[:min(topSkills, len(top))] {
		fmt.Fprintf(&b, "    %s: %d\n", call.Name, call.Count)
	}

	return b.String()
}

// windowsText は、窓ごとのフェーズ区間、繰り返した打刻、異常を返します。窓が無ければ空です。
func windowsText(windows []window.Window) string {
	if len(windows) == 0 {
		return ""
	}

	var b strings.Builder

	fmt.Fprintf(&b, "\n窓 %d 件\n", len(windows))

	for _, w := range windows {
		b.WriteString("  " + w.ID)
		if w.Client() == event.OpenCode {
			fmt.Fprintf(&b, " [%s]", event.OpenCode)
		}

		if total := w.TotalSec(); total != nil {
			fmt.Fprintf(&b, "  合計 %ds", *total)
		}

		b.WriteString("\n")

		for _, phase := range w.Phases() {
			fmt.Fprintf(&b, "    %s → %s: %ds\n", phase.From, phase.To, phase.DurationSec)
		}

		for _, mark := range window.MarkOrder {
			if n := len(w.Marks[mark]); n > 1 {
				fmt.Fprintf(&b, "    %s は %d 回打刻されている\n", mark, n)
			}
		}

		for _, anomaly := range w.Anomalies() {
			fmt.Fprintf(&b, "    ⚠ %s: %s\n", anomaly.Kind, anomaly.Detail)
		}
	}

	return b.String()
}

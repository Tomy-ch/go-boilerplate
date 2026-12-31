// Package window は、打刻ファイルから開発の窓を組み立て、フェーズの区間を導きます。
//
// 窓は 1 つの作業単位で、セッションとは別です。何を 1 つと数えるかは ADR-0010
// (development-window-as-feedback-unit) にあります。
package window

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
)

const (
	// Opened は、窓の開始の打刻です。
	Opened = "openedAt"
	// Closed は、窓の終了の打刻です。
	Closed = "closedAt"
)

const (
	// BranchMissing は、ブランチを観測できなかったことを表します。
	BranchMissing BranchState = "missing"
	// BranchAmbiguous は、観測したブランチが 1 つに定まらないことを表します。
	BranchAmbiguous BranchState = "ambiguous"
)

const (
	// MissingOpen は、開始の打刻が無い窓です。
	MissingOpen AnomalyKind = "missing-open"
	// Unclosed は、終了の打刻が無い窓です。
	Unclosed AnomalyKind = "unclosed"
	// OutOfOrder は、打刻の時刻が前後している窓です。
	OutOfOrder AnomalyKind = "out-of-order"
)

const (
	headsPrefix = "refs/heads/"
	unobserved  = "-"
)

// MarkOrder は、打刻の正準の順序です。
var MarkOrder = []string{
	Opened,
	"planApprovedAt",
	"implStartedAt",
	"commitAt",
	"reviewStartedAt",
	"prOpenedAt",
	"mergedAt",
	Closed,
}

var observationPattern = regexp.MustCompile(`^(-|refs/heads/[A-Za-z0-9][A-Za-z0-9._/-]*)\t(-|[a-f0-9]{40}|[a-f0-9]{64})$`)

// BranchState は、ブランチを 1 つに決められなかった理由です。
type BranchState string

// AnomalyKind は、異常の種別です。
type AnomalyKind string

// Window は、1 つの窓です。
type Window struct {
	ID string
	// Marks は、打刻の名前から、時刻順に並べた epoch 秒への対応です。
	Marks map[string][]int64
	// Branch は、観測したブランチの名前です。1 つに決まらなければ空で、BranchState が理由を持ちます。
	// どちらも空なら、観測の記録がありません。
	Branch      string
	BranchState BranchState
	WorkCommits []string
	// CodexTranscript は、Codex の記録のパスです。空文字は、記録の無い Codex の窓を表します。
	CodexTranscript   *string
	CodexSessionID    *string
	ClaudeSessionID   *string
	OpenCodeSessionID *string
	FeedbackNote      string
	FeedbackFiltered  bool
	Worker            bool
	WorkerNote        string
}

// Phase は、隣り合う 2 つの打刻が張る区間です。
type Phase struct {
	From      string `json:"from"`
	To        string `json:"to"`
	StartedAt int64  `json:"startedAt"`
	EndedAt   int64  `json:"endedAt"`
	// DurationSec は、打刻が前後していれば負になります。
	DurationSec int64 `json:"durationSec"`
}

// Anomaly は、そのままでは指標にできない窓の状態です。
type Anomaly struct {
	Kind   AnomalyKind `json:"kind"`
	Detail string      `json:"detail"`
}

// Collect は、打刻の置き場 marks から、窓を ID の順に組み立てます。置き場が無ければ 0 件です。
// 読めないファイルと通常でないファイルは無いものとして扱い、同じ窓の残りは取り込みます。
func Collect(marks fs.FS) ([]Window, error) {
	entries, err := fs.ReadDir(marks, ".")
	if xerrors.Is(err, fs.ErrNotExist) {
		return []Window{}, nil
	}

	if err != nil {
		return nil, xerrors.Wrap(err, "打刻の置き場を読めません")
	}

	windows := []Window{}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		names, err := fs.ReadDir(marks, entry.Name())
		if err != nil {
			return nil, xerrors.Wrap(err, "窓の打刻を読めません")
		}

		files := map[string]string{}

		for _, name := range names {
			// FIFO は、書き手が現れるまで開けない。
			if !name.Type().IsRegular() {
				continue
			}

			if content, err := fs.ReadFile(marks, path.Join(entry.Name(), name.Name())); err == nil {
				files[name.Name()] = string(content)
			}
		}

		windows = append(windows, fromFiles(entry.Name(), files))
	}

	return windows, nil
}

func fromFiles(id string, files map[string]string) Window {
	_, worker := files["worker"]
	w := Window{
		ID:                id,
		Marks:             map[string][]int64{},
		CodexTranscript:   trimmed(files, "codexTranscript"),
		CodexSessionID:    trimmed(files, "codexSessionId"),
		ClaudeSessionID:   trimmed(files, "claudeSessionId"),
		OpenCodeSessionID: trimmed(files, "opencodeSessionId"),
		FeedbackNote:      files["feedbackNote"],
		FeedbackFiltered:  files["feedbackFiltered"] == "true\n",
		Worker:            worker,
		WorkerNote:        files["workerNote"],
	}

	for _, name := range MarkOrder {
		if epochs := parseMarks(files[name]); len(epochs) > 0 {
			w.Marks[name] = epochs
		}
	}

	if observations, ok := files["branchObservations"]; ok {
		w.Branch, w.BranchState, w.WorkCommits = observedBranch(observations)
	}

	return w
}

func trimmed(files map[string]string, name string) *string {
	content, ok := files[name]
	if !ok {
		return nil
	}

	return new(strings.TrimSpace(content))
}

// parseMarks は、1 行に 1 つの epoch 秒を時刻順に返します。正の整数でない行は落とします。
func parseMarks(content string) []int64 {
	var epochs []int64

	for line := range strings.SplitSeq(content, "\n") {
		if epoch, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64); err == nil && epoch > 0 {
			epochs = append(epochs, epoch)
		}
	}

	slices.Sort(epochs)

	return epochs
}

// observedBranch は、ブランチの観測から、ブランチの名前、決められなかった理由、打刻したコミットを返します。
func observedBranch(content string) (string, BranchState, []string) {
	var branches, commits []string

	for row := range strings.SplitSeq(strings.TrimRightFunc(content, unicode.IsSpace), "\n") {
		parts := observationPattern.FindStringSubmatch(row)
		if parts == nil {
			return "", BranchMissing, nil
		}

		ref, commit := parts[1], parts[2]
		if !slices.Contains(branches, ref) {
			branches = append(branches, ref)
		}

		if commit != unobserved && !slices.Contains(commits, commit) {
			commits = append(commits, commit)
		}
	}

	if len(branches) > 1 {
		return "", BranchAmbiguous, nil
	}

	if branches[0] == unobserved {
		return "", BranchMissing, nil
	}

	return strings.TrimPrefix(branches[0], headsPrefix), "", commits
}

// Client は、窓を動かしたクライアントを返します。
func (w Window) Client() event.Client {
	if w.OpenCodeSessionID != nil {
		return event.OpenCode
	}

	if w.CodexTranscript == nil && w.CodexSessionID == nil {
		return event.Claude
	}

	return event.Codex
}

// At は、mark の最初の打刻を返します。2 つ目の戻り値は、打刻があるかどうかです。
func (w Window) At(mark string) (int64, bool) {
	epochs := w.Marks[mark]
	if len(epochs) == 0 {
		return 0, false
	}

	return epochs[0], true
}

// Phases は、隣り合う打刻の間に区間を張ります。欠けた打刻は飛ばして、次の打刻へつなぎます。
func (w Window) Phases() []Phase {
	phases := []Phase{}
	from, startedAt := "", int64(0)

	for _, to := range MarkOrder {
		endedAt, ok := w.At(to)
		if !ok {
			continue
		}

		if from != "" {
			phases = append(phases, Phase{
				From: from, To: to, StartedAt: startedAt, EndedAt: endedAt, DurationSec: endedAt - startedAt,
			})
		}

		from, startedAt = to, endedAt
	}

	return phases
}

// Anomalies は、指標にする前に人が見るべき状態を並べます。
func (w Window) Anomalies() []Anomaly {
	anomalies := []Anomaly{}

	if _, ok := w.At(Opened); !ok {
		anomalies = append(anomalies, Anomaly{Kind: MissingOpen, Detail: "openedAt が無く、窓の開始時刻が決まらない"})
	}

	if _, ok := w.At(Closed); !ok {
		anomalies = append(anomalies, Anomaly{Kind: Unclosed, Detail: "closedAt が無く、まだ開いているか閉じ損ねている"})
	}

	for _, phase := range w.Phases() {
		if phase.DurationSec < 0 {
			anomalies = append(anomalies, Anomaly{
				Kind: OutOfOrder, Detail: phase.From + " が " + phase.To + " より後に打刻されている",
			})
		}
	}

	return anomalies
}

// SubstantiveMarks は、開始と終了のほかの打刻を、正準の順序で返します。
func (w Window) SubstantiveMarks() []string {
	return slices.DeleteFunc(slices.Clone(MarkOrder), func(mark string) bool {
		return mark == Opened || mark == Closed || len(w.Marks[mark]) == 0
	})
}

// IsSubstantive は、窓に実質的な活動の記録があるかを返します。開始と終了のほかの打刻があるか、activity に発話、
// ツールの呼び出しか失敗、中断のどれかがあれば真です。activity が nil なら打刻だけで決めます。
func (w Window) IsSubstantive(activity *event.Facts) bool {
	if len(w.SubstantiveMarks()) > 0 {
		return true
	}

	if activity == nil {
		return false
	}

	return activity.ToolCalls > 0 || activity.Interrupts > 0 ||
		(activity.Prompts != nil && *activity.Prompts > 0) ||
		(activity.ToolFailures != nil && *activity.ToolFailures > 0)
}

// TotalSec は、窓の開始から終了までの秒数です。どちらかの打刻が無ければ nil です。
func (w Window) TotalSec() *int64 {
	opened, hasOpened := w.At(Opened)
	closed, hasClosed := w.At(Closed)

	if !hasOpened || !hasClosed {
		return nil
	}

	return new(closed - opened)
}

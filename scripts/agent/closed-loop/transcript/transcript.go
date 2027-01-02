// Package transcript は、窓のセッションの記録を、窓の期間だけ読みます。
package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/window"
	"go-boilerplate/scripts/agent/closed-loop/zstdlog"
)

const logSuffix = ".jsonl"

var errUnidentified = xerrors.New("窓のセッションの記録と確かめられません")

var sessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// Source は、セッションの記録と clone の置き場です。
type Source struct {
	// ClaudeProjects は、Claude の記録の置き場です。空なら、Claude の窓は読めません。
	ClaudeProjects string
	// CodexHome は、Codex の設定の置き場です。
	CodexHome string
	// CommonDir は、この clone の git の共通ディレクトリです。
	CommonDir string
	Git       Git
}

// Activity は、窓の期間の活動です。
type Activity struct {
	// Facts は、どこで作業した分も数えます。
	Facts    event.Facts
	Sessions int
	// Events は、この clone の中の作業だけです。要約に渡り、公開の issue に載りうるためです。nil にはなりません。
	Events []event.Event
}

// Read は、窓の開始と終了の間の活動を返します。両端の秒は、隣の窓と二重に数えないよう含めません。
// 記録を確かめられないか、期間に活動が無ければ nil です。
func (s Source) Read(w window.Window) *Activity {
	period, ok := between(w)
	if !ok {
		return nil
	}

	var read func(window.Window, *membership, report.Period) (Activity, error)
	switch w.Client() {
	case event.Claude:
		read = s.readClaude
	case event.Codex:
		read = s.readCodex
	default:
		return nil
	}

	activity, err := read(w, newMembership(s.Git, s.CommonDir), period)
	if err != nil || activity.Sessions == 0 {
		return nil
	}

	return &activity
}

func between(w window.Window) (report.Period, bool) {
	opened, hasOpened := w.At(window.Opened)
	closed, hasClosed := w.At(window.Closed)
	period := report.Period{From: opened + 1, To: closed - 1}

	return period, hasOpened && hasClosed && period.From <= period.To
}

func (s Source) readClaude(w window.Window, clone *membership, period report.Period) (Activity, error) {
	if s.ClaudeProjects == "" || w.ClaudeSessionID == nil || !sessionIDPattern.MatchString(*w.ClaudeSessionID) {
		return Activity{}, errUnidentified
	}

	lines, err := claudeLines(s.ClaudeProjects, *w.ClaudeSessionID)
	if err != nil {
		return Activity{}, err
	}

	var events []event.Event

	for _, e := range within(event.Claude, lines, period) {
		if e.SessionID != nil && *e.SessionID == *w.ClaudeSessionID {
			events = append(events, e)
		}
	}

	activity := activityOf(event.Claude, events)

	for _, e := range events {
		if e.Cwd != nil && clone.contains(*e.Cwd, time.Unix(e.At, 0)) {
			activity.Events = append(activity.Events, e)
		}
	}

	return activity, nil
}

// claudeLines は、セッションの記録の行を返します。別の checkout で再開したセッションは、同じ行を写した 2 つ目の
// ファイルを持つことがあるので、重なる行は 1 つにします。
func claudeLines(projects, session string) ([]string, error) {
	root, err := filepath.EvalSymlinks(projects)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}

	var lines []string

	seen := map[string]bool{}

	for _, entry := range entries {
		file := filepath.Join(root, entry.Name(), session+logSuffix)
		if _, err := os.Stat(file); err != nil || !entry.IsDir() {
			continue
		}

		content, err := readRegular(file)
		if err != nil {
			return nil, err
		}

		for line := range strings.SplitSeq(content, "\n") {
			if !seen[line] {
				seen[line] = true
				lines = append(lines, line)
			}
		}
	}

	return lines, nil
}

func (s Source) readCodex(w window.Window, clone *membership, period report.Period) (Activity, error) {
	if w.CodexTranscript == nil || w.CodexSessionID == nil {
		return Activity{}, errUnidentified
	}

	files, err := codexFiles(s.CodexHome, *w.CodexTranscript)
	if err != nil {
		return Activity{}, err
	}

	content, err := readFirst(files)
	if err != nil {
		return Activity{}, err
	}

	lines := strings.Split(content, "\n")
	header := decode(lines[0])
	payload, _ := header["payload"].(map[string]any)

	if session, _ := payload["id"].(string); header["type"] != "session_meta" ||
		!sessionIDPattern.MatchString(session) || session != *w.CodexSessionID {
		return Activity{}, errUnidentified
	}

	activity := activityOf(event.Codex, within(event.Codex, lines[1:], period))
	activity.Events = append(activity.Events, within(event.Codex, inClone(lines[1:], payload["cwd"], clone), period)...)

	return activity, nil
}

// codexFiles は、打刻された記録 file を探す場所を、試す順に返します。Codex は、記録を圧縮することと、アーカイブの
// 置き場へ移すことがあります。
func codexFiles(home, file string) ([]string, error) {
	if !filepath.IsAbs(file) || filepath.Ext(file) != logSuffix {
		return nil, errUnidentified
	}

	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}

	file = filepath.Clean(file)
	if relative, found := strings.CutPrefix(file, home+string(filepath.Separator)); found {
		file = filepath.Join(resolved, relative)
	}

	active, archived := filepath.Join(resolved, "sessions"), filepath.Join(resolved, "archived_sessions")

	switch {
	case inside(active, file):
		moved := filepath.Join(archived, filepath.Base(file))

		return []string{file, file + zstdlog.Suffix, moved, moved + zstdlog.Suffix}, nil
	case inside(archived, file):
		return []string{file, file + zstdlog.Suffix}, nil
	default:
		return nil, errUnidentified
	}
}

func inside(dir, file string) bool {
	return strings.HasPrefix(file, dir+string(filepath.Separator))
}

// inClone は、この clone の中で記録された行だけを返します。作業場所は cwd から始まり、turn_context の行で変わります。
func inClone(lines []string, cwd any, clone *membership) []string {
	contains := func(cwd any, at time.Time) bool {
		place, ok := cwd.(string)

		return ok && clone.contains(place, at)
	}

	var kept []string

	for _, line := range lines {
		record := decode(line)
		payload, _ := record["payload"].(map[string]any)

		if record["type"] == "turn_context" {
			cwd = payload["cwd"]

			continue
		}

		timestamp, _ := record["timestamp"].(string)

		at, err := time.Parse(time.RFC3339, timestamp)
		if err != nil || !contains(cwd, at) {
			continue
		}

		if own, found := payload["cwd"]; !found || contains(own, at) {
			kept = append(kept, line)
		}
	}

	return kept
}

// decode は、JSON のオブジェクトの行を読みます。オブジェクトでなければ nil です。
func decode(line string) map[string]any {
	var record map[string]any
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		return nil
	}

	return record
}

// within は、行のイベントのうち、期間に入るものを返します。読めない行は落とします。
func within(client event.Client, lines []string, period report.Period) []event.Event {
	var events []event.Event

	for _, line := range lines {
		parsed, _ := event.Parse(client, line)
		for _, e := range parsed {
			if period.Contains(e.At) {
				events = append(events, e)
			}
		}
	}

	return events
}

// activityOf は、1 つのセッションの events を数えます。Events は空のまま返します。
func activityOf(client event.Client, events []event.Event) Activity {
	return Activity{Facts: event.Summarize(client, events), Sessions: min(len(events), 1), Events: []event.Event{}}
}

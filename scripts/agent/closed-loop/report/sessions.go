package report

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/zstdlog"
)

const (
	// NotProvided は、置き場を指定されなかったことを表します。
	NotProvided Status = "not-provided"
	// Complete は、すべて読めたことを表します。
	Complete Status = "complete"
	// Partial は、一部を読めなかったことを表します。
	Partial Status = "partial"
	// Failed は、1 件も読めなかったことを表します。
	Failed Status = "failed"
)

var errNotRegular = xerrors.New("セッション記録を読めません")

// Status は、記録をどこまで読めたかです。
type Status string

// Coverage は、1 つの置き場をどこまで読めたかの内訳です。
type Coverage struct {
	Status                Status `json:"status"`
	FilesRead             int    `json:"filesRead"`
	FilesIncomplete       int    `json:"filesIncomplete"`
	DirectoriesUnreadable int    `json:"directoriesUnreadable"`
}

// Inputs は、クライアントごとの Coverage です。
type Inputs struct {
	Claude Coverage `json:"claude"`
	Codex  Coverage `json:"codex"`
}

// Sessions は、セッションの記録の報告です。
type Sessions struct {
	Summary Summary `json:"summary"`
	Inputs  Inputs  `json:"inputs"`
	// UncalledSkills は、宣言されていて期間内に呼ばれなかったスキルです。Claude の記録を読み切って活動が
	// あり、Codex の記録に欠けも活動も無いときだけ決まり、それ以外は nil です。
	UncalledSkills []string `json:"uncalledSkills"`
}

// ReadSessions は、記録の置き場 claudeDir と codexDir を読み、期間の報告を返します。nil の置き場は読みません。
func ReadSessions(claudeDir, codexDir *string, period Period, declaredSkills []string) Sessions {
	claude, claudeSessions := readInput(claudeDir, event.Claude, period, readLog)
	codex, codexSessions := readInput(codexDir, event.Codex, period, readLog)
	summary := Summarize(slices.Concat(claudeSessions, codexSessions), period)

	codexSilent := codex.Status == NotProvided || (codex.Status == Complete && len(codexSessions) == 0)

	var uncalled []string
	if claude.Status == Complete && codexSilent && summary.SkillCalls != nil {
		uncalled = uncalledSkills(declaredSkills, summary.SkillCalls)
	}

	return Sessions{Summary: summary, Inputs: Inputs{Claude: claude, Codex: codex}, UncalledSkills: uncalled}
}

func uncalledSkills(declared []string, calls event.SkillCalls) []string {
	uncalled := []string{}

	for _, name := range declared {
		if !slices.ContainsFunc(calls, func(call event.SkillCall) bool { return call.Name == name }) {
			uncalled = append(uncalled, name)
		}
	}

	slices.Sort(uncalled)

	return uncalled
}

// readInput は、置き場 dir の記録を読めた範囲と、期間に活動のあったセッションを返します。
func readInput(
	dir *string, client event.Client, period Period, read func(file string) (string, error),
) (Coverage, []event.Facts) {
	if dir == nil {
		return Coverage{Status: NotProvided}, nil
	}

	var (
		coverage Coverage
		sessions []event.Facts
	)

	coverage.walk(*dir, func(file string) {
		content, err := read(file)
		if err != nil {
			coverage.FilesIncomplete++

			return
		}

		facts, complete := parseSession(content, client, period)

		coverage.FilesRead++

		if !complete {
			coverage.FilesIncomplete++
		}

		if facts != nil {
			sessions = append(sessions, *facts)
		}
	})

	switch {
	case coverage.FilesIncomplete+coverage.DirectoriesUnreadable == 0:
		coverage.Status = Complete
	case coverage.FilesRead > 0:
		coverage.Status = Partial
	default:
		coverage.Status = Failed
	}

	return coverage, sessions
}

// walk は、dir の下の .jsonl と、それを圧縮した .jsonl.zst の通常のファイルを名前順に read へ渡し、渡せないものを
// 数えます。同じ記録の両方があれば、.jsonl だけを渡します。
func (c *Coverage) walk(dir string, read func(file string)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.DirectoriesUnreadable++

		return
	}

	for _, entry := range entries {
		file := filepath.Join(dir, entry.Name())
		plain, compressed := strings.CutSuffix(entry.Name(), zstdlog.Suffix)

		switch {
		case entry.IsDir():
			c.walk(file, read)
		case !strings.HasSuffix(plain, ".jsonl"):
		case compressed && hasFile(entries, plain):
		case entry.Type().IsRegular():
			read(file)
		default:
			c.FilesIncomplete++
		}
	}
}

// hasFile は、名前順の entries に、通常のファイルの name があるかを返します。
func hasFile(entries []os.DirEntry, name string) bool {
	i, found := slices.BinarySearchFunc(entries, name, func(entry os.DirEntry, name string) int {
		return strings.Compare(entry.Name(), name)
	})

	return found && entries[i].Type().IsRegular()
}

// readLog は、通常のファイルの中身を返します。名前が .zst で終われば展開します。末尾のリンクはたどらず、FIFO でも
// 待ちません。
func readLog(file string) (string, error) {
	f, err := os.OpenFile(filepath.Clean(file), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}

	defer func() { _ = f.Close() }()

	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", errNotRegular
	}

	if filepath.Ext(file) == zstdlog.Suffix {
		return zstdlog.Expand(f)
	}

	content, err := io.ReadAll(f)

	return string(content), err
}

// parseSession は、1 ファイルの記録を畳みます。期間に活動が無ければ nil を返します。2 つ目の戻り値は、
// 読み切れたかどうかです。読めない行か、期間内に名前の分からないスキルの呼び出しがあれば false です。
func parseSession(content string, client event.Client, period Period) (*event.Facts, bool) {
	var events []event.Event

	complete := true

	for line := range strings.SplitSeq(content, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}

		parsed, readable := event.Parse(client, line)
		complete = complete && readable

		for _, e := range parsed {
			if !period.Contains(e.At) {
				continue
			}

			events = append(events, e)

			if e.Kind == event.KindSkillInvoke && (e.Skill == nil || *e.Skill == "") {
				complete = false
			}
		}
	}

	if len(events) == 0 {
		return nil, complete
	}

	return new(event.Summarize(client, events)), complete
}

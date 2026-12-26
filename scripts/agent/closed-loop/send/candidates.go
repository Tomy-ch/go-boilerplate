package send

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
)

const (
	feedbackLabel  = "feedback"
	windowIDPrefix = "window_id:"
)

const (
	// absent は、窓の Issue が無いことを表します。
	absent matchKind = iota
	// conflict は、窓の Issue を 1 つに決められないことを表します。
	conflict
	// found は、窓の Issue が 1 つに決まったことを表します。
	found
)

var errIssueList = xerrors.New("Issue 一覧の形式が不正です")

var titlePattern = regexp.MustCompile(`^\[feedback\] .+ \(([\w-]+)\)$`)

// matchKind は、既存の Issue との照合の結果です。
type matchKind int

// listed は、Issue の一覧の 1 件です。
type listed struct {
	number   int
	title    string
	body     string
	feedback bool
}

// existing は、窓の ID が書かれた Issue です。observation は、本文を送出が書いた形のまま読み返せたときだけあります。
type existing struct {
	number      int
	observation *issue.Observation
}

// candidates は、窓の ID から、その ID が書かれた Issue への対応です。
type candidates map[string][]existing

// label は、Issue のラベルです。
type label struct {
	Name *string `json:"name"`
}

// parseCandidates は、gh の --slurp の出力を読みます。
func parseCandidates(output string) (candidates, error) {
	var pages [][]json.RawMessage
	if err := json.Unmarshal([]byte(output), &pages); err != nil {
		return nil, xerrors.Wrap(errIssueList, err.Error())
	}

	if len(pages) == 0 {
		return nil, errIssueList
	}

	indexed, seen := candidates{}, map[int]bool{}

	for _, page := range pages {
		if page == nil {
			return nil, errIssueList
		}

		for _, row := range page {
			if err := indexed.add(row, seen); err != nil {
				return nil, err
			}
		}
	}

	return indexed, nil
}

// add は、一覧の 1 行を加えます。PR の行は加えません。seen は、これまでに加えた Issue の番号です。
func (c candidates) add(row json.RawMessage, seen map[int]bool) error {
	item, isIssue, err := parseListed(row)
	if err != nil || !isIssue {
		return err
	}

	if seen[item.number] {
		return xerrors.Wrap(errIssueList, "重複があります")
	}

	seen[item.number] = true
	ids, observation := identify(item)

	for _, id := range ids {
		c[id] = append(c[id], existing{number: item.number, observation: observation})
	}

	return nil
}

// parseListed は、一覧の 1 行を読みます。2 つ目の戻り値は、PR でなく Issue かどうかです。
func parseListed(row json.RawMessage) (listed, bool, error) {
	var raw struct {
		Number      int             `json:"number"`
		Title       *string         `json:"title"`
		Body        json.RawMessage `json:"body"`
		Labels      []*label        `json:"labels"`
		PullRequest json.RawMessage `json:"pull_request"` //nolint:tagliatelle // GitHub の API の名前
	}

	if err := json.Unmarshal(row, &raw); err != nil {
		return listed{}, false, xerrors.Wrap(errIssueList, err.Error())
	}

	if len(raw.PullRequest) > 0 {
		return listed{}, false, nil
	}

	var body string
	if !validNumber(raw.Number) || raw.Title == nil || raw.Labels == nil || json.Unmarshal(raw.Body, &body) != nil {
		return listed{}, false, errIssueList
	}

	item := listed{number: raw.Number, title: *raw.Title, body: body}

	for _, l := range raw.Labels {
		if l == nil || l.Name == nil {
			return listed{}, false, xerrors.Wrap(errIssueList, "ラベルが不正です")
		}

		item.feedback = item.feedback || *l.Name == feedbackLabel
	}

	return item, true, nil
}

// identify は、Issue の件名と観測ブロックに書かれた窓の ID と、読み返せた観測を返します。観測は、ブロックが 1 つで、
// 送出が書いた形のままで、ID が 1 つに揃い、件名かラベルが Feedback Issue のものであるときだけ返します。
func identify(item listed) ([]string, *issue.Observation) {
	title := titlePattern.FindStringSubmatch(item.title)
	blocks := observationBlocks(item.body)

	var ids []string
	if title != nil {
		ids = title[1:2]
	}

	for _, id := range recordedIDs(blocks) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}

	if len(blocks) != 1 || len(ids) != 1 || (!item.feedback && title == nil) {
		return ids, nil
	}

	raw := strings.Join(blocks[0], "\n")

	observation := issue.ParseObservation(raw)
	if observation == nil || !IsWindowID(observation.WindowID) || observation.Block() != raw || !absentOrValid(observation.ParentIssue) {
		return ids, nil
	}

	return ids, observation
}

// recordedIDs は、観測ブロックに書かれた窓の ID を、書かれた順に返します。複数の語からなる値は ID とみなしません。
func recordedIDs(blocks [][]string) []string {
	var ids []string

	for _, block := range blocks {
		for _, line := range block {
			value, found := strings.CutPrefix(line, windowIDPrefix)
			if words := strings.Fields(value); found && len(words) == 1 {
				ids = append(ids, words[0])
			}
		}
	}

	return ids
}

// observationBlocks は、本文の観測ブロックを、囲みも含めた行で返します。閉じていないブロックは、本文の終わりまでです。
func observationBlocks(body string) [][]string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")

	var blocks [][]string

	for i, line := range lines {
		if line != issue.BlockStart {
			continue
		}

		block := lines[i:]
		if end := slices.Index(block, issue.Fence); end >= 0 {
			block = block[:end+1]
		}

		blocks = append(blocks, block)
	}

	return blocks
}

// match は、窓 windowID の Issue を探します。claimed は、ほかの窓に結び付いている番号です。
func (c candidates) match(windowID string, claimed map[int]bool) (matchKind, existing) {
	items := c[windowID]
	if len(items) == 0 {
		return absent, existing{}
	}

	if len(items) != 1 || items[0].observation == nil || claimed[items[0].number] {
		return conflict, existing{}
	}

	return found, items[0]
}

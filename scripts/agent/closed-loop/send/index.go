package send

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	retired = "retired"

	// maxInteger は、JSON の番号と時刻に認める上限で、倍精度の最大安全整数です。
	maxInteger = 1<<53 - 1
)

var errIndex = xerrors.New("送出索引の形式が不正です")

// indexFields は、索引の項目に書いてよい欄です。
var indexFields = []string{
	"windowId", "branch", "parentIssue", "feedbackIssue", "workerObservation", "commentPending", "candidateComment", "updatedAt",
}

// index は、窓ごとの Feedback Issue や観測コメントの送出結果を控えます。
type index struct {
	Entries []entry `json:"entries"`
}

// entry は、窓 1 件の送出結果です。WorkerObservation は専用 Issue への観測コメントを確認したことを表します。
type entry struct {
	WindowID          string `json:"windowId"`
	Branch            string `json:"branch,omitempty"`
	ParentIssue       *int   `json:"parentIssue,omitempty"`
	FeedbackIssue     *int   `json:"feedbackIssue,omitempty"`
	WorkerObservation bool   `json:"workerObservation,omitempty"`
	// CommentPending は、廃止した旧い経路で、コメントの再送が保留されていたことを表します。
	CommentPending bool `json:"commentPending,omitempty"`
	// CandidateComment は、旧い経路の保留を廃止した窓で retired です。
	CandidateComment string `json:"candidateComment,omitempty"`
	UpdatedAt        int64  `json:"updatedAt"`
}

// parseIndex は、索引を読みます。上書きで記録を失わないよう、知らない欄や型の合わない値が 1 つでもあれば失敗します。
func parseIndex(content []byte) (index, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(content, &raw); err != nil {
		return index{}, xerrors.Wrap(errIndex, err.Error())
	}

	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw["entries"], &items); err != nil || items == nil || len(raw) != 1 {
		return index{}, errIndex
	}

	store := index{Entries: make([]entry, 0, len(items))}

	for _, item := range items {
		e, err := parseEntry(item)
		if err != nil {
			return index{}, err
		}

		if store.find(e.WindowID) != nil || (e.FeedbackIssue != nil && store.holds(*e.FeedbackIssue)) {
			return index{}, xerrors.Wrap(errIndex, "同じ窓か Issue が複数あります")
		}

		store.Entries = append(store.Entries, e)
	}

	return store, nil
}

func parseEntry(item map[string]json.RawMessage) (entry, error) {
	for name, value := range item {
		if !slices.Contains(indexFields, name) || bytes.Equal(value, []byte("null")) {
			return entry{}, xerrors.Wrap(errIndex, "項目の欄が不正です")
		}
	}

	content, _ := json.Marshal(item) //nolint:errchkjson // 読めた JSON の符号化は失敗しない

	var e entry
	if err := json.Unmarshal(content, &e); err != nil {
		return entry{}, xerrors.Wrap(errIndex, err.Error())
	}

	_, hasComment := item["candidateComment"]
	if strings.TrimSpace(e.WindowID) == "" || !absentOrValid(e.ParentIssue) || !absentOrValid(e.FeedbackIssue) ||
		(hasComment && e.CandidateComment != retired) || e.UpdatedAt < 0 || e.UpdatedAt > maxInteger {
		return entry{}, xerrors.Wrap(errIndex, "項目の値が不正です")
	}

	return e, nil
}

func absentOrValid(number *int) bool {
	return number == nil || validNumber(*number)
}

// validNumber は、Issue か PR の番号として認める値かどうかを返します。
func validNumber(number int) bool {
	return number > 0 && number <= maxInteger
}

func (s index) find(windowID string) *entry {
	if i := slices.IndexFunc(s.Entries, func(e entry) bool { return e.WindowID == windowID }); i >= 0 {
		return &s.Entries[i]
	}

	return nil
}

// holds は、番号の Issue が、いずれかの窓に結び付いているかどうかを返します。
func (s index) holds(issue int) bool {
	return slices.ContainsFunc(s.Entries, func(e entry) bool { return e.FeedbackIssue != nil && *e.FeedbackIssue == issue })
}

// with は、e を足した索引を返します。同じ窓があれば置き換えます。s は変えません。
func (s index) with(e entry) index {
	entries := slices.DeleteFunc(slices.Clone(s.Entries), func(old entry) bool { return old.WindowID == e.WindowID })
	entries = append(entries, e)
	slices.SortFunc(entries, func(a, b entry) int { return cmp.Compare(a.WindowID, b.WindowID) })

	return index{Entries: entries}
}

// retire は、旧い経路の保留を廃止した索引と、廃止した窓があったかどうかを返します。s は変えません。
func (s index) retire() (index, bool) {
	entries, changed := slices.Clone(s.Entries), false

	for i := range entries {
		if entries[i].CommentPending {
			entries[i].CommentPending, entries[i].CandidateComment, changed = false, retired, true
		}
	}

	return index{Entries: entries}, changed
}

// needsSend は、索引から見て窓を送る対象とするかを返します。e の nil は、索引に無い窓です。
func needsSend(e *entry) bool {
	return e == nil || (e.FeedbackIssue == nil && !e.WorkerObservation && e.CandidateComment != retired && !e.CommentPending)
}

// claimed は、窓に結び付いている Issue の番号です。
func (s index) claimed() map[int]bool {
	numbers := map[int]bool{}

	for _, e := range s.Entries {
		if e.FeedbackIssue != nil {
			numbers[*e.FeedbackIssue] = true
		}
	}

	return numbers
}

package weekly

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
)

const (
	// ReevaluationDays は、着地から測り直しまでの日数です。
	ReevaluationDays = 14

	daySec          = 24 * 60 * 60
	reasonCompleted = "completed"
)

var errNoReason = xerrors.New("閉じた理由の無い Issue があります")

// Closures は、集計の終わりまでに閉じた Issue の内訳です。
type Closures struct {
	Completed int `json:"completed"`
	// Incomparable は、完了のうち、分類から着地を決められず、再発と比べられないものです。
	Incomparable []int `json:"incomparable"`
	// Otherwise は、完了のほかの理由から件数への対応です。
	Otherwise map[string]int `json:"otherwise"`
	// Unparsed は、観測を読めず、上の内訳に入らない件数です。
	Unparsed int `json:"unparsed"`
}

// Reevaluation は、分類ごとの最後の着地と、その後の再発です。
type Reevaluation struct {
	Kind        issue.Kind `json:"key"`
	LandedIssue int        `json:"landedIssue"`
	LandedAt    int64      `json:"landedAt"`
	// Recurred は、着地より後、ReevaluationDays 日後まで（その時刻を含む）に作られた同じ分類の観測です。
	Recurred []int `json:"recurred"`
	// RecurredLater は、それより後、集計の終わりまでに作られた観測です。
	RecurredLater []int `json:"recurredLater"`
	// Due は、測り直しの時期が来たかどうかです。来るまでは、再発が無くても効いたとは言えません。
	Due bool `json:"due"`
}

// closure は、Issue が閉じた時刻と理由です。開いていれば、どちらもゼロ値です。
type closure struct {
	at     *int64
	reason string
}

// integration は、集計に使う統合 Issue です。
type integration struct {
	closure

	number  int
	sources []int
	kinds   []issue.Kind
}

// completion は、完了として閉じた Issue です。
type completion struct {
	number int
	at     int64
	kinds  []issue.Kind
}

// closure は、いま閉じているときだけ、時刻と理由を返します。開き直した Issue には前の時刻が残ります。
func (i Issue) closure() closure {
	if i.State != stateClosed {
		return closure{}
	}

	return closure{at: epoch(i.ClosedAt), reason: i.StateReason}
}

// by は、asOf までに閉じたかどうかを返します。
func (c closure) by(asOf int64) bool {
	return c.at != nil && *c.at <= asOf
}

func requireReasons(issues []Issue) error {
	var numbers []int

	for _, item := range issues {
		if item.State == stateClosed && item.StateReason == "" {
			numbers = append(numbers, item.Number)
		}
	}

	if len(numbers) > 0 {
		return xerrors.Wrap(errNoReason, References(numbers))
	}

	return nil
}

// completions は、asOf までに完了した Issue です。統合 Issue の分類は、元の観測が裏付けるものだけを残します。
func completions(observed []feedback, integrations []integration, asOf int64) []completion {
	var out []completion

	byNumber := map[int]feedback{}

	for _, item := range observed {
		byNumber[item.number] = item

		if item.reason == reasonCompleted && item.by(asOf) {
			out = append(out, completion{number: item.number, at: *item.at, kinds: item.kinds})
		}
	}

	for _, item := range integrations {
		if item.reason != reasonCompleted || !item.by(asOf) {
			continue
		}

		kinds := slices.DeleteFunc(slices.Clone(item.kinds), func(kind issue.Kind) bool {
			return !slices.ContainsFunc(item.sources, func(number int) bool {
				source, ok := byNumber[number]

				return ok && source.createdAt <= *item.at && slices.Contains(source.kinds, kind)
			})
		})

		out = append(out, completion{number: item.number, at: *item.at, kinds: kinds})
	}

	return out
}

func summarizeClosures(observed []feedback, integrations []integration, asOf int64) Closures {
	summary := Closures{Incomparable: []int{}, Otherwise: map[string]int{}}

	for _, item := range completions(observed, integrations, asOf) {
		summary.Completed++

		if len(item.kinds) == 0 {
			summary.Incomparable = append(summary.Incomparable, item.number)
		}
	}

	slices.Sort(summary.Incomparable)

	closures := make([]closure, 0, len(observed)+len(integrations))
	for _, item := range observed {
		closures = append(closures, item.closure)
	}

	for _, item := range integrations {
		closures = append(closures, item.closure)
	}

	for _, item := range closures {
		if item.by(asOf) && item.reason != reasonCompleted {
			summary.Otherwise[item.reason]++
		}
	}

	return summary
}

// reevaluate は、分類ごとの最後の着地を、その後に作られた同じ分類の観測と並べます。Recurred の多い順です。
func reevaluate(observed []feedback, integrations []integration, asOf int64) []Reevaluation {
	landings := map[issue.Kind]completion{}

	for _, item := range completions(observed, integrations, asOf) {
		for _, kind := range item.kinds {
			latest, ok := landings[kind]
			if !ok || item.at > latest.at || (item.at == latest.at && item.number < latest.number) {
				landings[kind] = item
			}
		}
	}

	out := make([]Reevaluation, 0, len(landings))

	for kind, landing := range landings {
		end := landing.at + ReevaluationDays*daySec
		out = append(out, Reevaluation{
			Kind: kind, LandedIssue: landing.number, LandedAt: landing.at,
			Recurred:      createdWithin(observed, kind, landing.at, min(end, asOf)),
			RecurredLater: createdWithin(observed, kind, end, asOf),
			Due:           asOf >= end,
		})
	}

	slices.SortFunc(out, func(a, b Reevaluation) int {
		return cmp.Or(cmp.Compare(len(b.Recurred), len(a.Recurred)), cmp.Compare(a.Kind, b.Kind))
	})

	return out
}

// createdWithin は、after より後、until までに作られた、分類 kind の観測の番号を返します。
func createdWithin(observed []feedback, kind issue.Kind, after, until int64) []int {
	numbers := []int{}

	for _, item := range observed {
		if slices.Contains(item.kinds, kind) && item.createdAt > after && item.createdAt <= until {
			numbers = append(numbers, item.number)
		}
	}

	slices.Sort(numbers)

	return numbers
}

// References は、Issue の番号を「#1 #2」の形に並べます。
func References(numbers []int) string {
	refs := make([]string, 0, len(numbers))
	for _, number := range numbers {
		refs = append(refs, "#"+strconv.Itoa(number))
	}

	return strings.Join(refs, " ")
}

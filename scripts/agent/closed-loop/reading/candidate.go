package reading

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf16"

	"go-boilerplate/scripts/agent/closed-loop/event"
)

const (
	reasonCorrective      reason = "corrective"
	reasonBeforeInterrupt reason = "before-interrupt"
	reasonAfterFailure    reason = "after-failure"
	reasonAroundSkill     reason = "around-skill"
	reasonConversation    reason = "conversation"
)

const (
	candidateLimit = 40
	// excerptUnits は、抜粋の長さの上限です。UTF-16 の単位で数えます。
	excerptUnits = 600
)

// correctiveMarkers は、人が是正したことを示す語です。丁寧な訂正や、黙って直した場合は拾えません。
var correctiveMarkers = []string{
	"違う", "ではなく", "じゃなく", "勘違い", "間違", "戻して", "そうじゃ", "誤読", "なんで", "why not",
}

// reason は、発話を選んだ理由です。
type reason string

// candidate は、モデルに読ませる 1 件の発話の抜粋です。
type candidate struct {
	at     int64
	reason reason
	text   string
}

// utterance は、モデルに読ませてよい発話です。
type utterance struct {
	at   int64
	text string
}

// selectMaterial は、読ませる発話を limit 件まで選び、時刻順に返します。多ければ、摩擦の兆候、スキルの呼び出しの前後、
// 通常の発話の順に残します。
func selectMaterial(events []event.Event, limit int) []candidate {
	ordered := slices.SortedStableFunc(slices.Values(events), func(a, b event.Event) int { return cmp.Compare(a.At, b.At) })
	spoken := readable(ordered)
	picked := friction(ordered, spoken)
	signs := len(picked)

	for _, c := range surroundings(ordered, spoken) {
		if !slices.ContainsFunc(picked[:signs], func(p candidate) bool { return p.at == c.at && p.text == c.text }) {
			picked = append(picked, c)
		}
	}

	picked = picked[:min(len(picked), limit)]
	slices.SortStableFunc(picked, func(a, b candidate) int { return cmp.Compare(a.at, b.at) })

	return picked
}

// readable は、人の発話のうち、本文があり、秘密情報らしき形を含まないものを返します。
func readable(ordered []event.Event) []utterance {
	var spoken []utterance

	for _, e := range ordered {
		if e.IsHumanPrompt() && e.Text != nil && *e.Text != "" && !LooksSecret(*e.Text) {
			spoken = append(spoken, utterance{at: e.At, text: *e.Text})
		}
	}

	return spoken
}

// friction は、うまくいかなかった兆候のある発話を、是正、中断と同じ秒以前の最後の発話、失敗と同じ秒以降の最初の
// 発話の順に返します。同じ秒の発話は 1 件だけ選びます。
func friction(ordered []event.Event, spoken []utterance) []candidate {
	var picked []candidate

	taken := map[int64]bool{}
	pick := func(i int, why reason) {
		if i < 0 || i >= len(spoken) || taken[spoken[i].at] {
			return
		}

		taken[spoken[i].at] = true
		picked = append(picked, candidate{at: spoken[i].at, reason: why, text: excerpt(spoken[i].text)})
	}

	for i, u := range spoken {
		if isCorrective(u.text) {
			pick(i, reasonCorrective)
		}
	}

	for _, e := range ordered {
		if e.Kind == event.KindInterrupt {
			pick(firstAfter(spoken, e.At)-1, reasonBeforeInterrupt)
		}
	}

	for _, e := range ordered {
		if e.Kind == event.KindToolResult && e.OK != nil && !*e.OK {
			pick(firstAfter(spoken, e.At-1), reasonAfterFailure)
		}
	}

	return picked
}

// surroundings は、スキルの呼び出しの前後の発話、それ以外の発話の順に、すべての発話を返します。
func surroundings(ordered []event.Event, spoken []utterance) []candidate {
	var around, rest []candidate

	near := map[int]bool{}

	for _, e := range ordered {
		if e.Kind != event.KindSkillInvoke {
			continue
		}

		after := firstAfter(spoken, e.At)
		for i := max(after-1, 0); i <= after && i < len(spoken); i++ {
			if !near[i] {
				near[i] = true
				around = append(around, candidate{at: spoken[i].at, reason: reasonAroundSkill, text: excerpt(spoken[i].text)})
			}
		}
	}

	for i, u := range spoken {
		if !near[i] {
			rest = append(rest, candidate{at: u.at, reason: reasonConversation, text: excerpt(u.text)})
		}
	}

	return append(around, rest...)
}

// firstAfter は、at より後の最初の発話の位置を返します。無ければ len(spoken) です。
func firstAfter(spoken []utterance, at int64) int {
	if i := slices.IndexFunc(spoken, func(u utterance) bool { return u.at > at }); i >= 0 {
		return i
	}

	return len(spoken)
}

// isCorrective は、是正の語を含むかどうかを返します。ハーネスの注入を引用した発話は含めません。
func isCorrective(text string) bool {
	return !event.IsInjected(text) &&
		slices.ContainsFunc(correctiveMarkers, func(marker string) bool { return strings.Contains(text, marker) })
}

// excerpt は、空白の並びを 1 つにまとめ、excerptUnits を超えた分を切ります。
func excerpt(text string) string {
	flat := strings.Join(strings.FieldsFunc(text, isSpace), " ")

	encoded := utf16.Encode([]rune(flat))
	if len(encoded) <= excerptUnits {
		return flat
	}

	return string(utf16.Decode(encoded[:excerptUnits])) + "…"
}

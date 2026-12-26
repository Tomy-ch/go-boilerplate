package issue

import (
	"strings"
	"unicode"
)

// Improvement は、改善案が書かれる節です。
const Improvement = "Suggested Improvement"

// SectionNames は、本文に置く H2 節の名前を、本文に並ぶ順に持ちます。
var SectionNames = []string{
	"Outcome",
	"Friction",
	"AI Misunderstanding",
	"Skill / Rule Gap",
	"Tooling Gap",
	"Human Intervention",
	Improvement,
	"Evidence",
}

// Heading は、行が H2 の見出しなら、見出しの文を返します。`##` の後の空白は無くてもかまいません。
func Heading(line string) (string, bool) {
	text, found := strings.CutPrefix(line, "##")
	if !found || strings.HasPrefix(text, "#") {
		return "", false
	}

	text = strings.TrimSpace(text)

	return text, text != ""
}

// ParseSections は、本文を H2 節の名前から内容への対応にします。見出しの大文字と小文字は区別せず、キーは
// SectionNames の表記です。知らない見出しと空の節は入りません。同じ節が重なれば、最後の空でない内容が残ります。
func ParseSections(body string) map[string]string {
	sections, current, lines := map[string]string{}, "", []string{}
	flush := func() {
		if text := strings.TrimSpace(strings.Join(lines, "\n")); current != "" && text != "" {
			sections[current] = text
		}

		lines = nil
	}

	for raw := range strings.SplitSeq(body, "\n") {
		if heading, ok := Heading(raw); ok {
			flush()

			current = canonicalName(heading)

			continue
		}

		lines = append(lines, strings.TrimRightFunc(raw, unicode.IsSpace))
	}

	flush()

	return sections
}

func canonicalName(heading string) string {
	for _, name := range SectionNames {
		if strings.EqualFold(name, heading) {
			return name
		}
	}

	return ""
}

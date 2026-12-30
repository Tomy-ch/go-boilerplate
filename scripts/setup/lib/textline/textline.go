// Package textline は、決まった形の 1 行を探し、差し替える。
package textline

import (
	"slices"
	"strings"
	"unicode/utf8"
)

const terminators = "\n\r\u2028\u2029"

// Line は、差し替える行の探し方と、代わりに書く行。
type Line struct {
	Prefix string
	Text   string
}

type span struct {
	start int
	end   int
}

// Contains は、content に text とちょうど同じ行があるかを返す。行の区切りは Replace と同じ。空の行は数えない。
func Contains(content, text string) bool {
	return slices.Contains(strings.FieldsFunc(content, func(r rune) bool { return strings.ContainsRune(terminators, r) }), text)
}

// First は、content のうち prefix で始まる最初の行と、見つかったかを返す。行の区切りは Replace と同じで、行には含めない。
func First(content, prefix string) (string, bool) {
	at, found := locate(content, prefix)

	return content[at.start:at.end], found
}

// Replace は、content のうち line.Prefix で始まる最初の行を line.Text に差し替え、差し替えたかを返す。
// 行の終わりの文字は変えない。
func Replace(content string, line Line) (string, bool) {
	at, found := locate(content, line.Prefix)
	if !found {
		return content, false
	}

	return content[:at.start] + line.Text + content[at.end:], true
}

func locate(content, prefix string) (span, bool) {
	start := 0

	for {
		end := len(content)
		if at := strings.IndexAny(content[start:], terminators); at >= 0 {
			end = start + at
		}

		if strings.HasPrefix(content[start:], prefix) {
			return span{start: start, end: end}, true
		}

		if end == len(content) {
			return span{}, false
		}

		_, size := utf8.DecodeRuneInString(content[end:])
		start = end + size
	}
}

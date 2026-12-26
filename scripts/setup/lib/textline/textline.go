// Package textline は、行の先頭の形で決まる 1 行を差し替える。
package textline

import (
	"strings"
	"unicode/utf8"
)

const terminators = "\n\r\u2028\u2029"

// Line は、差し替える行の探し方と、代わりに書く行。
type Line struct {
	Prefix string
	Text   string
}

// Replace は、content のうち line.Prefix で始まる最初の行を line.Text に差し替え、差し替えたかを返す。
// 行の終わりの文字は変えない。
func Replace(content string, line Line) (string, bool) {
	start := 0

	for {
		end := len(content)
		if at := strings.IndexAny(content[start:], terminators); at >= 0 {
			end = start + at
		}

		if strings.HasPrefix(content[start:], line.Prefix) {
			return content[:start] + line.Text + content[end:], true
		}

		if end == len(content) {
			return content, false
		}

		_, size := utf8.DecodeRuneInString(content[end:])
		start = end + size
	}
}

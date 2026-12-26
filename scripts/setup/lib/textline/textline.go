// Package textline は、行の先頭の形で決まる 1 行を差し替える。
package textline

import "strings"

const terminators = "\n\r\u2028\u2029"

// Replace は、content のうち prefix で始まる最初の行を line に差し替え、差し替えたかを返す。行の終わりの文字は変えない。
func Replace(content, prefix, line string) (string, bool) {
	start := 0
	if !strings.HasPrefix(content, prefix) {
		at := strings.Index(content, "\n"+prefix)
		if at < 0 {
			return content, false
		}

		start = at + 1
	}

	end := len(content)
	if at := strings.IndexAny(content[start:], terminators); at >= 0 {
		end = start + at
	}

	return content[:start] + line + content[end:], true
}

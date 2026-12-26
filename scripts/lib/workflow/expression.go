package workflow

import "strings"

const (
	expressionOpen  = "${{"
	expressionClose = "}}"
)

// ExpressionCode は、text のうち `${{ }}` の中のコードだけを残し、式の外と、式の中の文字列を空白にして返す。
// 長さは変わらない。閉じていない式は、末尾までを式として扱う。
func ExpressionCode(text string) string {
	code := []byte(strings.Repeat(" ", len(text)))

	inside, quoted := false, false
	for i := 0; i < len(text); i++ {
		switch {
		case !inside:
			if strings.HasPrefix(text[i:], expressionOpen) {
				inside = true
				i += len(expressionOpen) - 1
			}
		case text[i] == '\'':
			// 文字列の中の引用符は '' と書く。閉じてすぐ開くので、分けて扱わなくてよい。
			quoted = !quoted
		case quoted:
		case strings.HasPrefix(text[i:], expressionClose):
			inside = false
			i += len(expressionClose) - 1
		default:
			code[i] = text[i]
		}
	}

	return string(code)
}

// ConditionCode は、`if:` の値から文字列を除いたコードを返す。`if:` は、全体が式なら `${{ }}` を省ける。
func ConditionCode(condition string) string {
	if !strings.Contains(condition, expressionOpen) {
		condition = expressionOpen + condition + expressionClose
	}

	return ExpressionCode(condition)
}

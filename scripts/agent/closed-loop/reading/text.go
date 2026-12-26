package reading

import (
	"strings"
	"unicode"
	"unicode/utf16"
)

const (
	// spaces は、空白とみなす文字です。正規表現の文字クラスの中に置きます。\s は全角の空白などに当たらないので、
	// 検査をすり抜けさせないために使いません。isSpace と同じ文字を指します。
	spaces = `\t\n\v\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`
	// lineBreaks は、行を区切る文字です。正規表現の文字クラスの中に置きます。
	lineBreaks = `\n\r\x{2028}\x{2029}`
)

const (
	nextLine      = '\u0085'
	byteOrderMark = '\uFEFF'
	// unitShift は、サロゲートの片割れを、文字として書ける範囲へ移す幅です。
	unitShift = 0x10000
)

func isSpace(r rune) bool {
	return (unicode.IsSpace(r) && r != nextLine) || r == byteOrderMark
}

func trim(text string) string {
	return strings.TrimFunc(text, isSpace)
}

// units は、text を UTF-16 の 1 単位が 1 文字になる形に直します。長さの下限と上限を UTF-16 の単位で数えるためです。
// BMP の文字は変わりません。
func units(text string) string {
	var b strings.Builder

	for _, unit := range utf16.Encode([]rune(text)) {
		r := rune(unit)
		if utf16.IsSurrogate(r) {
			r += unitShift
		}

		b.WriteRune(r)
	}

	return b.String()
}

// foldASCII は、word の英字の大文字と小文字を区別しない正規表現を返します。(?i) は、K や s に見える ASCII でない
// 文字にも当たるので使いません。
func foldASCII(word string) string {
	var b strings.Builder

	for _, r := range word {
		if unicode.IsLetter(r) {
			b.WriteString("[" + string(unicode.ToUpper(r)) + string(unicode.ToLower(r)) + "]")
		} else {
			b.WriteRune(r)
		}
	}

	return b.String()
}

package reading

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	assigned   = `[` + spaces + `]*[:=][` + spaces + `]*["']?`
	credential = `[^` + spaces + `:@/]+`
	// maxArgument は、引用符を外した 1 つの引数として読むバイト数です。
	maxArgument = 1024
)

// secretPatterns は、秘密情報らしき形です。モデルに渡す材料と、公開する文の両方に使います
// （docs/design/security.md「Secrets」）。
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bASIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.-]*://` + credential + `:` + credential + `@`),
	// 前に単語の境界を置くと、SONAR_TOKEN= のような環境変数の名前に当たらない。
	regexp.MustCompile(`(?:` + foldASCII("token") + `|` + foldASCII("secret") + `|` + foldASCII("credential") + `|` +
		foldASCII("password") + `|` + foldASCII("passwd") + `|` + foldASCII("api") + `[_-]?` + foldASCII("key") + `)` +
		assigned + `[A-Za-z0-9_\-.+/]{12,}`),
	// 短い語なので、cwd のような無関係な語に当たらないよう前を区切る。
	regexp.MustCompile(`(?:^|[` + spaces + `_\-.])(?:` + foldASCII("pass") + `|` + foldASCII("pwd") + `)` +
		assigned + `[A-Za-z0-9_\-.+/]{8,}`),
	regexp.MustCompile(`\b` + foldASCII("bearer") + `[` + spaces + `]+[A-Za-z0-9_\-.=]{20,}`),
}

var (
	// credentialOption は、利用者名とパスワードを渡す引数の名前です。-u は、値を続けて書けます。
	credentialOption = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:-u[` + spaces + `]*=?|--user(?:[` + spaces + `]+|=))`)
	// continuedLine は、行の終わりの \ で次の行に続く所です。
	continuedLine     = regexp.MustCompile(`\\\r?\n`)
	argumentWithLogin = regexp.MustCompile(`(?s)^[^:/]+:.{6}`)
)

// LooksSecret は、秘密情報らしき形を含むかどうかを返します。
func LooksSecret(text string) bool {
	text = units(text)

	return slices.ContainsFunc(secretPatterns, func(p *regexp.Regexp) bool { return p.MatchString(text) }) || passesLogin(text)
}

// passesLogin は、利用者名とパスワードを渡す引数を含むかどうかを返します。
func passesLogin(text string) bool {
	text = continuedLine.ReplaceAllString(text, "")

	for {
		option := credentialOption.FindStringIndex(text)
		if option == nil {
			return false
		}

		if argumentWithLogin.MatchString(argument(text[option[1]:])) {
			return true
		}

		// 名前の後の区切りは、次の引数の前の区切りでもある。
		text = text[option[1]-1:]
	}
}

// argument は、text の先頭にある 1 つの引数を、シェルと同じように引用符と \ を外して返します。同じ行で閉じない引用符は、
// 引数の外のものとみなして読み飛ばします。maxArgument を超えた所で、読むのをやめます。
func argument(text string) string {
	var (
		b     strings.Builder
		quote rune
	)

	for text != "" && b.Len() < maxArgument {
		r, size := utf8.DecodeRuneInString(text)
		text = text[size:]

		switch {
		case quote == 0 && isSpace(r):
			return b.String()
		case r == quote:
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			if closes(text, r) {
				quote = r
			}
		case r == '\\' && escapes(quote, text):
			_, size = utf8.DecodeRuneInString(text)
			b.WriteString(text[:size])
			text = text[size:]
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// closes は、quote が同じ行で閉じるかどうかを返します。
func closes(text string, quote rune) bool {
	for i := 0; i < len(text); i++ {
		switch rune(text[i]) {
		case quote:
			return true
		case '\n', '\r':
			return false
		case '\\':
			if escapes(quote, text[i+1:]) {
				i++
			}
		}
	}

	return false
}

// escapes は、quote の中の \ が、続く rest の先頭の文字を逃がすかどうかを返します。quote は、引用符の外なら 0 です。
func escapes(quote rune, rest string) bool {
	switch quote {
	case 0:
		return rest != ""
	case '"':
		return rest != "" && strings.Contains("\"\\$`", rest[:1])
	default:
		return false
	}
}

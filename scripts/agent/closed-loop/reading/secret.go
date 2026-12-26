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
	// maxArgument は、1 つの引数として読むバイト数です。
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
	credentialOption  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:-u[` + spaces + `]*=?|--user(?:[` + spaces + `]+|=))`)
	argumentWithLogin = regexp.MustCompile(`(?s)^[^:/]+:.{6}`)
)

// LooksSecret は、秘密情報らしき形を含むかどうかを返します。
func LooksSecret(text string) bool {
	text = units(text)

	return slices.ContainsFunc(secretPatterns, func(p *regexp.Regexp) bool { return p.MatchString(text) }) || passesLogin(text)
}

// passesLogin は、利用者名とパスワードを渡す引数を含むかどうかを返します。
func passesLogin(text string) bool {
	for {
		option := credentialOption.FindStringIndex(text)
		if option == nil {
			return false
		}

		if argumentWithLogin.MatchString(argument(head(text[option[1]:], maxArgument))) {
			return true
		}

		// 名前の後の区切りは、次の引数の前の区切りでもある。
		text = text[option[1]-1:]
	}
}

// argument は、text の先頭にある 1 つの引数を、シェルと同じように引用符を外して返します。同じ行で閉じない引用符は、
// 引数の外のものとみなして読み飛ばします。
func argument(text string) string {
	var b strings.Builder

	for text != "" {
		r, size := utf8.DecodeRuneInString(text)
		if isSpace(r) {
			break
		}

		text = text[size:]

		if r != '"' && r != '\'' {
			b.WriteRune(r)

			continue
		}

		if end := strings.IndexAny(text, "\n\r"+string(r)); end >= 0 && text[end] == byte(r) {
			b.WriteString(text[:end])
			text = text[end+1:]
		}
	}

	return b.String()
}

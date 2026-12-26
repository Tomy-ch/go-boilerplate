package reading

import (
	"regexp"
	"slices"
)

const (
	assigned   = `[` + spaces + `]*[:=][` + spaces + `]*["']?`
	notSpace   = `[^` + spaces + `]`
	credential = `[^` + spaces + `:@/]+`
	// optionUser は、引数で渡す利用者名です。URL の中と違い、メールアドレスの形もあります。
	optionUser = `(?:[^` + spaces + `:/"']|"[^":/]*"|'[^':/]*')`
	// optionStart は、利用者名とパスワードを渡す引数です。-u は、値を続けて書けます。
	optionStart = `(?:^|[^A-Za-z0-9_-])(?:-u[` + spaces + `]*=?|--user(?:[` + spaces + `]+|=))`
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
	regexp.MustCompile(optionStart + optionUser + `+:(?:"[^"]{6,}|'[^']{6,}|[^` + spaces + `"']` + notSpace + `{5,})`),
	regexp.MustCompile(optionStart + optionUser + `*(?:"[^":/]*:[^"]{6,}|'[^':/]*:[^']{6,})`),
	regexp.MustCompile(`\b` + foldASCII("bearer") + `[` + spaces + `]+[A-Za-z0-9_\-.=]{20,}`),
}

// LooksSecret は、秘密情報らしき形を含むかどうかを返します。
func LooksSecret(text string) bool {
	text = units(text)

	return slices.ContainsFunc(secretPatterns, func(p *regexp.Regexp) bool { return p.MatchString(text) })
}

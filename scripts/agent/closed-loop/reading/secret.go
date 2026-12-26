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
	// maxArgument は、引用符の無い 1 つの引数として読むバイト数です。
	maxArgument = 1024
)

// secretPatterns は、秘密情報らしき形です（docs/design/security.md「Secrets」）。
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
	credentialOption = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(?:-u[` + spaces + `]*=?|--user(?:[` + spaces + `]+|=|["'\\]))`)
	quotedValue      = regexp.MustCompile(`^(?:"([^"\\\n\r]*)"|'([^'\\\n\r]*)')`)
	plainValue       = regexp.MustCompile(`^[^"'\\` + spaces + `]*`)
	loginValue       = regexp.MustCompile(`^[^:/]+:.{6}`)
	// gitRemote は、git push -u に渡す、SSH のリモートです。利用者名とパスワードと同じ形なので、全体を決めた文字に限ります。
	gitRemote = regexp.MustCompile(`^git@[A-Za-z0-9.-]+:[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
)

// LooksSecret は、秘密情報らしき形を含むかどうかを返します。
func LooksSecret(text string) bool {
	text = units(text)

	return slices.ContainsFunc(secretPatterns, func(p *regexp.Regexp) bool { return p.MatchString(text) }) || passesLogin(text)
}

// passesLogin は、利用者名とパスワードを渡す引数を含むかどうかを返します。値を読み取れない引数も、含むものとみなします。
func passesLogin(text string) bool {
	for {
		option := credentialOption.FindStringIndex(text)
		if option == nil {
			return false
		}

		if hidesLogin(text[option[0]:option[1]], text[option[1]:]) {
			return true
		}

		// 名前の後の区切りは、次の引数の前の区切りでもある。
		text = text[option[1]-1:]
	}
}

// hidesLogin は、引数の名前 name の後の rest が、利用者名とパスワードを渡すか、読み取れないかどうかを返します。
func hidesLogin(name, rest string) bool {
	last := name[len(name)-1:]

	// 名前とくっついた引用符は、値を始めるものとは限らず、引数の全体を閉じることもある。
	switch {
	case last == `\`:
		return true
	case startsInQuote(last):
		return quoteHidesValue(last + rest)
	case last == "u" && startsInQuote(rest):
		return quoteHidesValue(rest)
	default:
		return mayBeLogin(rest)
	}
}

// mayBeLogin は、rest の先頭の値が、利用者名とパスワードに見えるか、読み取れないかどうかを返します。読み取るのは、
// 引用符も \ も無い、maxArgument までの 1 語と、中に \ も改行も無い 1 組の引用符だけです。
func mayBeLogin(rest string) bool {
	if pair := quotedValue.FindStringSubmatch(rest); pair != nil {
		return !endsArgument(rest[len(pair[0]):]) || passesPassword(pair[1]+pair[2])
	}

	limited := head(rest, maxArgument)

	value := plainValue.FindString(limited)
	if value == limited && len(limited) < len(rest) {
		return true
	}

	after := rest[len(value):]

	switch {
	case endsArgument(after):
		return passesPassword(value)
	case value == "" || after[0] == '\\' || loginValue.MatchString(value):
		return true
	case strings.Contains(value, ":"):
		return len(after) > 1
	default:
		return quoteHidesValue(after)
	}
}

func passesPassword(value string) bool {
	return loginValue.MatchString(value) && !gitRemote.MatchString(value)
}

// quoteHidesValue は、rest の先頭の引用符が、引数を閉じるのでなく、値の続きを囲むかもしれないかどうかを返します。
func quoteHidesValue(rest string) bool {
	quoted := rest[1:]

	end := strings.IndexAny(quoted, "\n\r"+rest[:1])
	if end < 0 {
		return strings.ContainsAny(quoted, `:\`)
	}

	return strings.ContainsAny(quoted[:end], `:\`) || strings.HasPrefix(quoted[end+1:], ":") || startsInQuote(quoted[end+1:])
}

func endsArgument(rest string) bool {
	r, size := utf8.DecodeRuneInString(rest)

	return size == 0 || isSpace(r)
}

func startsInQuote(text string) bool {
	return strings.HasPrefix(text, `"`) || strings.HasPrefix(text, "'")
}

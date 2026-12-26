package reading

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

const (
	// minQuote と maxQuote は、引用とみなす一致の長さです。UTF-16 の単位で数えます。
	minQuote = 10
	maxQuote = 40
	// proseWords は、ASCII だけの文を文章とみなす語の数です。
	proseWords = 5
	omittedURL = "（URL 省略）"
	githubHost = `[Gg][Ii][Tt][Hh][Uu][Bb]\.[Cc][Oo][Mm]`
)

var githubURL = foldASCII("http") + `[Ss]?://(?:` + foldASCII("redirect") + `\.)?` + githubHost + `/[\w./#-]*`

var (
	fenceLinePattern = regexp.MustCompile(`(^|[` + lineBreaks + `])[ \t>]*(?:` + "```" + `|~~~)[^` + lineBreaks + `]*`)
	htmlBlockPattern = regexp.MustCompile(`(^|[` + lineBreaks + `])([ \t>*+-]*)<([A-Za-z/!?])`)
	mentionPattern   = regexp.MustCompile(`(^|[^A-Za-z0-9])@([A-Za-z0-9])`)
	filePathPattern  = regexp.MustCompile(`[\w.-]+(?:/[\w.-]+)+`)
	githubURLPattern = regexp.MustCompile(githubURL)
	fileNamePattern  = regexp.MustCompile(`\.(?:md|ya?ml|[jt]sx?|json|go|sh|sql)$`)
	nonASCIIPattern  = regexp.MustCompile(`[^\x21-\x7e` + spaces + `]`)
	// wordedNamePattern は、鍵の接頭辞と同じ綴りで始まる、枝やスキルの名前です。英字だけの短い語と短い数字を
	// つないだものに限ります。
	wordedNamePattern = regexp.MustCompile(`\b[spr]k(?:[-_](?:[a-z]{1,15}|[0-9]{1,4}))+([^\w-]|$)`)
)

// 次の式は、rewrite が各位置から当てるので、先頭に固定します。
var (
	threadStart    = regexp.MustCompile(`^(?:` + foldASCII("www") + `\.)?` + githubHost + `(/[\w.-]+/[\w.-]+/(?:` + foldASCII("issues") + `|` + foldASCII("pull") + `|` + foldASCII("discussions") + `)/[0-9])`)
	githubURLStart = regexp.MustCompile(`^` + githubURL)
	urlStart       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://[^\t\n\v\f\r ()<>` + "`" + `"'\x{80}-\x{10FFFF}]+`)
	referenceStart = regexp.MustCompile(`^([\w-]+/[\w.-]+)#([0-9]+)`)
)

var observationLines = []*regexp.Regexp{
	regexp.MustCompile(`^(?:phases|skills):$`),
	regexp.MustCompile(`^window_id: [A-Za-z0-9][\w-]*$`),
	regexp.MustCompile(`^client: (?:claude|codex)$`),
	regexp.MustCompile(`^branch: [A-Za-z0-9][\w./-]*$`),
	regexp.MustCompile(`^(?:branch_state|pr_state): (?:missing|ambiguous)$`),
	regexp.MustCompile(`^(?:pr|parent_issue|opened_at|closed_at|sessions|prompts|tool_calls|tool_failures|interrupts|dropped_sections): [0-9]+$`),
	regexp.MustCompile(`^summary_state: ` + oneOf(issue.SummaryStates) + `$`),
	regexp.MustCompile(`^model_kinds: (?:none|` + oneOf(issue.Kinds) + `(?:,` + oneOf(issue.Kinds) + `)*)$`),
	regexp.MustCompile(`^  - \{from: ` + oneOf(window.MarkOrder) + `, to: ` + oneOf(window.MarkOrder) + `, sec: -?[0-9]+\}$`),
	regexp.MustCompile(`^  [A-Za-z0-9][\w-]*: [0-9]+$`),
}

// PublishableObservation は、観測ブロックが決めた形の行だけででき、秘密情報らしき形を含まないかどうかを返します。
func PublishableObservation(block string) bool {
	lines := strings.Split(block, "\n")
	last := len(lines) - 1

	if last < 2 || lines[0] != issue.BlockStart || lines[last] != issue.Fence {
		return false
	}

	for _, line := range lines[1:last] {
		if !slices.ContainsFunc(observationLines, func(form *regexp.Regexp) bool { return form.MatchString(line) }) {
			return false
		}
	}

	return !looksSecret(wordedNamePattern.ReplaceAllString(block, "$1"))
}

// publishableSections は、節を公開できる形に直し、空になった節、秘密情報らしき形を含む節、材料を引用した節を落とします。
func publishableSections(sections map[string]string, candidates []candidate) map[string]string {
	excerpts := make([]string, 0, len(candidates))
	for _, c := range candidates {
		excerpts = append(excerpts, neutralize(c.text))
	}

	kept := map[string]string{}

	for name, text := range sections {
		published := neutralize(text)
		if published == "" || looksSecret(published) {
			continue
		}

		compared := comparable(published)
		if !slices.ContainsFunc(excerpts, func(e string) bool { return quotes(compared, e) }) {
			kept[name] = published
		}
	}

	return kept
}

// neutralize は、後ろの節を隠す記法、ほかのリポジトリのスレッドに逆リンクを残す書き方、GitHub 以外の URL、
// メンションを、害の無い表記に直します。
func neutralize(text string) string {
	text = fenceLinePattern.ReplaceAllString(text, "$1")
	text = strings.ReplaceAll(text, "<!--", "&lt;!--")
	text = htmlBlockPattern.ReplaceAllString(text, "$1$2&lt;$3")
	text = rewrite(text, githubThread)
	text = rewrite(text, foreignURL)
	text = rewrite(text, shortReference)
	text = mentionPattern.ReplaceAllString(text, "$1＠$2")

	return trim(text)
}

// rewrite は、text の各位置で find を試し、当たった長さを置き換えます。find は、その位置の前と後ろの文を受け取り、
// 当たらなければ長さ 0 を返します。
func rewrite(text string, find func(before, rest string) (int, string)) string {
	var b strings.Builder

	for i := 0; i < len(text); {
		length, replacement := find(text[:i], text[i:])
		if length == 0 {
			_, length = utf8.DecodeRuneInString(text[i:])
			replacement = text[i : i+length]
		}

		b.WriteString(replacement)

		i += length
	}

	return b.String()
}

// githubThread は、GitHub のスレッドを指すホスト名を、逆リンクを残さないホスト名に直します。
func githubThread(before, rest string) (int, string) {
	m := threadStart.FindStringSubmatch(rest)
	if m == nil || endsInName(before, ".-") {
		return 0, ""
	}

	return len(m[0]) - len(m[1]), "redirect.github.com"
}

// foreignURL は、GitHub のクエリの無い URL を除いて、URL を伏せます。
func foreignURL(before, rest string) (int, string) {
	if known := githubURLStart.FindString(rest); known != "" && !strings.HasPrefix(rest[len(known):], "?") {
		return 0, ""
	}

	if endsInName(before, "") {
		return 0, ""
	}

	return len(urlStart.FindString(rest)), omittedURL
}

// shortReference は、owner/name#番号 を、逆リンクを残さない URL に直します。ファイル名に続く番号は直しません。
func shortReference(before, rest string) (int, string) {
	m := referenceStart.FindStringSubmatch(rest)
	if m == nil || endsInName(before, "./-") || startsInName(rest[len(m[0]):]) {
		return 0, ""
	}

	if fileNamePattern.MatchString(m[1]) {
		return len(m[0]), m[0]
	}

	return len(m[0]), "https://redirect.github.com/" + m[1] + "/issues/" + m[2]
}

// endsInName は、text が ASCII の英数字か下線か、extra のどれかで終わるかどうかを返します。
func endsInName(text, extra string) bool {
	r, size := utf8.DecodeLastRuneInString(text)

	return size > 0 && (isWord(r) || strings.ContainsRune(extra, r))
}

func startsInName(text string) bool {
	r, size := utf8.DecodeRuneInString(text)

	return size > 0 && (isWord(r) || r == '-')
}

func isWord(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

// comparable は、URL とパス、空白と引用の記号を除き、引用かどうかを比べる形にします。
func comparable(published string) string {
	published = strings.ReplaceAll(published, omittedURL, "")
	published = githubURLPattern.ReplaceAllString(published, "")
	published = filePathPattern.ReplaceAllString(published, "")

	return units(strings.Map(func(r rune) rune {
		if isSpace(r) || r == '>' || r == '`' {
			return -1
		}

		return r
	}, published))
}

// quotes は、comparable にした節が、抜粋を引用しているかどうかを返します。maxQuote に満たない抜粋は、文章のときだけ
// 引用とみなします。
func quotes(section, excerpt string) bool {
	compared := []rune(comparable(excerpt))
	length := min(len(compared), maxQuote)

	if length < minQuote || (length < maxQuote && !isProse(excerpt)) {
		return false
	}

	for start := range len(compared) - length + 1 {
		if strings.Contains(section, string(compared[start:start+length])) {
			return true
		}
	}

	return false
}

func isProse(text string) bool {
	return nonASCIIPattern.MatchString(text) || len(strings.FieldsFunc(text, isSpace)) >= proseWords
}

func oneOf[T ~string](words []T) string {
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, regexp.QuoteMeta(string(word)))
	}

	return "(?:" + strings.Join(quoted, "|") + ")"
}

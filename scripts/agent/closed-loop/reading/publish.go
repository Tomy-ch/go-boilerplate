package reading

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

const (
	// Accepted は、公開できることを表します。
	Accepted Refusal = ""
	// RefusedSensitive は、秘密情報らしき形を含むことを表します。
	RefusedSensitive Refusal = "秘密に見える"
	// RefusedEmpty は、文が空であることを表します。
	RefusedEmpty Refusal = "空"
	// RefusedMarkup は、公開できる形に直すと何も残らないことを表します。
	RefusedMarkup Refusal = "公開できる形に直すと空になる"
)

const (
	// minQuote と maxQuote は、引用とみなす一致の長さです。UTF-16 の単位で数えます。
	minQuote = 10
	maxQuote = 40
	// proseWords は、ASCII だけの文を文章とみなす語の数です。
	proseWords = 5
	// maxPath は、引用符の無い場所として、根の後に読むバイト数です。
	maxPath    = 4096
	omittedURL = "（URL 省略）"
	// omittedPath は、手元のファイルの場所の代わりに置く文です。
	omittedPath = "（パス省略）"
	// pathEnd は、手元のファイルの場所を区切る文字です。正規表現の文字クラスの中に置きます。
	pathEnd    = spaces + "`" + `"'<>|、。，．「」『』（）【】`
	githubHost = `[Gg][Ii][Tt][Hh][Uu][Bb]\.[Cc][Oo][Mm]`
)

// urlTail は、URL に続く 1 文字です。
const urlTail = `[^\t\n\v\f\r ()<>` + "`" + `"'\x{80}-\x{10FFFF}]`

var githubURL = foldASCII("http") + `[Ss]?://(?:` + foldASCII("redirect") + `\.)?` + githubHost + `/[\w./#-]*`

var (
	fenceLinePattern    = regexp.MustCompile(`(^|[` + lineBreaks + `])[ \t>]*(?:` + "```" + `|~~~)[^` + lineBreaks + `]*`)
	leadingFencePattern = regexp.MustCompile(`^(?:[` + spaces + `>]*(?:` + "```" + `|~~~)[^` + lineBreaks + `]*)+`)
	fenceStartPattern   = regexp.MustCompile("^[ >]*(?:```+|~~~+) ?")
	htmlBlockPattern    = regexp.MustCompile(`(^|[` + lineBreaks + `])([ \t>*+-]*)<([A-Za-z/!?])`)
	mentionPattern      = regexp.MustCompile(`(^|[^A-Za-z0-9])@([A-Za-z0-9])`)
	filePathPattern     = regexp.MustCompile(`[\w.-]+(?:/[\w.-]+)+`)
	githubURLPattern    = regexp.MustCompile(githubURL)
	fileNamePattern     = regexp.MustCompile(`\.(?:md|ya?ml|[jt]sx?|json|go|sh|sql)$`)
	nonASCIIPattern     = regexp.MustCompile(`[^\x21-\x7e` + spaces + `]`)
	// wordedNamePattern は、鍵の接頭辞と同じ綴りで始まる、枝やスキルの名前です。英字だけの短い語と短い数字を
	// つないだものに限ります。
	wordedNamePattern = regexp.MustCompile(`\b[spr]k(?:[-_](?:[a-z]{1,15}|[0-9]{1,4}))+([^\w-]|$)`)
)

// 次の式は、rewrite が各位置から当てるので、先頭に固定します。
var (
	threadStart = regexp.MustCompile(`^(?:` + foldASCII("www") + `\.)?` + githubHost + `(/[\w.-]+/[\w.-]+/(?:` +
		foldASCII("issues") + `|` + foldASCII("pull") + `|` + foldASCII("discussions") + `)/[0-9])`)
	githubURLStart = regexp.MustCompile(`^` + githubURL)
	urlStart       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://` + urlTail + `+`)
	localRootStart = regexp.MustCompile(`^(?:file://|~/|\$(?:HOME|\{HOME\})/|/(?:Users|home|root|private|tmp|var/folders|Volumes)/|` +
		`(?:[A-Za-z]:\\|\\\\)(?:[^\\` + "`" + `"'<>|:、。` + lineBreaks + `]+\\)*|[A-Za-z]:/)`)
	pathRestStart  = regexp.MustCompile(`^(?:\\ |[^` + pathEnd + `])*`)
	plainNameStart = regexp.MustCompile(`^(?:\\ |[A-Za-z0-9._~@%+=#$&-])+`)
	// namedFileStart は、拡張子のある名前です。
	namedFileStart = regexp.MustCompile(`^.*?\.[A-Za-z][A-Za-z0-9._~@%+=#$&-]*`)
	// optionAfter は、` の中で、拡張子のある名前の後に続く引数です。
	optionAfter    = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9]*( --?[A-Za-z][^/\\.=]*(?:=[^/\\]*)?)$`)
	queryAfter     = regexp.MustCompile(`^[\w./#-]+\?` + urlTail + `*`)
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

// Refusal は、公開できない理由です。
type Refusal string

// Publishable は、text を公開できる形に直して返します。公開できなければ、空の文と理由を返します。
func Publishable(text string) (string, Refusal) {
	if trim(text) == "" {
		return "", RefusedEmpty
	}

	// 直すと秘密の形が消えることも、現れることもあるので、前後の両方を見る。
	if LooksSecret(text) {
		return "", RefusedSensitive
	}

	published := neutralize(rewrite(text, localPath))

	switch {
	case published == "":
		return "", RefusedMarkup
	case LooksSecret(published):
		return "", RefusedSensitive
	default:
		return published, Accepted
	}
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

	return !LooksSecret(wordedNamePattern.ReplaceAllString(block, "$1"))
}

// publishableSections は、節を公開できる形に直し、空になった節、秘密情報らしき形を含む節、材料を引用した節を落とします。
func publishableSections(sections map[string]string, candidates []candidate) map[string]string {
	excerpts := make([]string, 0, len(candidates))
	for _, c := range candidates {
		excerpts = append(excerpts, quotable(c.text)...)
	}

	kept := map[string]string{}

	for name, text := range sections {
		published, refusal := Publishable(text)
		if refusal != Accepted {
			continue
		}

		// 場所を伏せると、続く引用まで消えることがあるので、伏せる前の文で比べる。
		compared := comparison(neutralize(text))
		if !slices.ContainsFunc(excerpts, func(e string) bool { return quotes(compared, e) }) {
			kept[name] = published
		}
	}

	return kept
}

// neutralize は、後ろの節を隠す記法、ほかのリポジトリのスレッドに逆リンクを残す書き方、GitHub 以外の URL、
// メンションを、害の無い表記に直します。
func neutralize(text string) string {
	// 端の空白を最後に除くと、その後ろの囲みやタグが行の頭に来て、直す前の形に戻る。
	text = trim(leadingFencePattern.ReplaceAllString(text, ""))

	return disarm(fenceLinePattern.ReplaceAllString(text, "$1"))
}

// quotable は、抜粋を、節と比べる形に直します。抜粋は 1 行なので、囲みで始まるものは、行ごと消さずに記号だけを外します。
// 記号の次の 1 語は、囲みの言語の名前のことも発話のこともあるので、残した形と外した形の両方を返します。
func quotable(excerpt string) []string {
	fence := fenceStartPattern.FindString(excerpt)
	if fence == "" {
		return []string{disarm(excerpt)}
	}

	said := trim(excerpt[len(fence):])
	_, rest, _ := strings.Cut(said, " ")

	return []string{disarm(said), disarm(rest)}
}

// disarm は、囲みの行のほかを直します。
func disarm(text string) string {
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

	// 前の位置で当たらなかった並びに当て直すと、- でつながった長い文で、時間が長さの 2 乗になる。
	if first, _ := utf8.DecodeRuneInString(rest); !isLetter(first) || endsInName(before, "") || insideScheme(before) {
		return 0, ""
	}

	return len(urlStart.FindString(rest)), omittedURL
}

// insideScheme は、before の終わりが、前の位置で URL のスキームの頭として試した並びの途中かどうかを返します。
func insideScheme(before string) bool {
	for i := len(before) - 1; i >= 0; i-- {
		r := rune(before[i])
		if !strings.ContainsRune("+.-", r) && (!isWord(r) || r == '_') {
			return false
		}

		if isLetter(r) && !endsInName(before[:i], "") {
			return true
		}
	}

	return false
}

// shortReference は、owner/name#番号 を、逆リンクを残さない URL に直します。ファイル名に続く番号は直しません。
func shortReference(before, rest string) (int, string) {
	if endsInName(before, "./-") {
		return 0, ""
	}

	m := referenceStart.FindStringSubmatch(rest)
	if m == nil || startsInName(rest[len(m[0]):]) {
		return 0, ""
	}

	if fileNamePattern.MatchString(m[1]) {
		return len(m[0]), m[0]
	}

	link, after := "https://redirect.github.com/"+m[1]+"/issues/"+m[2], rest[len(m[0]):]

	// リンクに直すと、続く ? までが 1 つの URL になる。
	if query := queryAfter.FindString(after); query != "" {
		return len(m[0]) + len(query), omittedURL
	}

	if strings.HasPrefix(after, "?") {
		link += " "
	}

	// + は URL のスキームに使えるので、離さないと、前の語までが 1 つの URL になる。
	if strings.HasSuffix(before, "+") {
		link = " " + link
	}

	return len(m[0]), link
}

// localPath は、手元のファイルの場所を伏せます。決めた根（/Users/ や ~/ など）で始まるものだけに当たり、相対パスは残します。
func localPath(before, rest string) (int, string) {
	root := localRootStart.FindString(rest)
	if root == "" || endsInName(before, ".-/") {
		return 0, ""
	}

	if quoted := quotedLength(before, rest); quoted > 0 {
		return quoted, omittedPath
	}

	tail := pathRestStart.FindString(head(rest[len(root):], maxPath))

	return len(root) + pathLength(tail[:balanced(tail)]), omittedPath
}

// head は、text の先頭の、limit バイトまでです。文字の途中では切りません。
func head(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}

	return text[:limit]
}

// pathLength は、根に続く文のうち、場所とみなす長さです。拡張子の後にひらがなが続けば、そこで文に戻ったとみなします。
func pathLength(tail string) int {
	// 逃がした空白の \ は、区切りではない。
	separated := strings.ReplaceAll(tail, `\ `, "  ")

	for start := 0; ; {
		end := strings.IndexAny(separated[start:], `/\`)
		if end < 0 {
			return start + nameLength(tail[start:])
		}

		if file := namedFileStart.FindString(tail[start : start+end]); file != "" && startsInHiragana(tail[start+len(file):]) {
			return start + len(file)
		}

		start += end + 1
	}
}

// nameLength は、場所の最後の名前の長さです。日本語の文が続くことがあるので、ASCII の並びか、拡張子までとします。
func nameLength(text string) int {
	length := len(namedFileStart.FindString(text))

	// v2 のような版の番号も拡張子に見えるので、ひらがなか行番号の : が来るまでは、次の拡張子まで進む。
	for !startsInHiragana(text[length:]) && !strings.HasPrefix(text[length:], ":") {
		next := len(namedFileStart.FindString(text[length:]))
		if next == 0 {
			break
		}

		length += next
	}

	return max(length, len(plainNameStart.FindString(text)))
}

func startsInHiragana(text string) bool {
	r, _ := utf8.DecodeRuneInString(text)

	return unicode.Is(unicode.Hiragana, r)
}

// quotedLength は、引用符で囲まれた場所の長さです。囲まれていなければ 0 です。
func quotedLength(before, rest string) int {
	quote, size := utf8.DecodeLastRuneInString(before)
	if size == 0 || !strings.ContainsRune("`"+`"'`, quote) {
		return 0
	}

	end := strings.IndexAny(rest, "\n\r"+string(quote))
	if end < 0 || !strings.HasPrefix(rest[end:], string(quote)) {
		return 0
	}

	// ほかの引用符は、シェルでは 1 つの引数を囲むので、中を分けない。
	if quote == '`' {
		if option := optionAfter.FindStringSubmatchIndex(rest[:end]); option != nil {
			return option[2]
		}
	}

	return end
}

// balanced は、開いていない閉じ括弧の手前までの長さです。
func balanced(text string) int {
	depth := 0

	for i, r := range text {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}

		if depth < 0 {
			return i
		}
	}

	return len(text)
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
	return r == '_' || (r >= '0' && r <= '9') || isLetter(r)
}

func isLetter(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

// comparison は、URL とパス、空白と引用の記号を除き、引用かどうかを比べる形にします。
func comparison(published string) string {
	published = strings.ReplaceAll(published, omittedURL, "")
	published = githubURLPattern.ReplaceAllString(published, "")
	published = filePathPattern.ReplaceAllString(published, "")

	return units(strings.Map(func(r rune) rune {
		if isSpace(r) || strings.ContainsRune(">`~", r) {
			return -1
		}

		return r
	}, published))
}

// quotes は、comparison にした節が、抜粋を引用しているかどうかを返します。maxQuote に満たない抜粋は、文章のときだけ
// 引用とみなします。
func quotes(section, excerpt string) bool {
	compared := []rune(comparison(excerpt))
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

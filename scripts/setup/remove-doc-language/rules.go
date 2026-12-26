package main

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/space"
)

const (
	translationSuffix = ".ja.md"
	// mentionClass は、本文に書かれたパスを作る文字。
	mentionClass = `[^` + space.Chars + "()\\[\\]\"'`|]"
)

const (
	keep verdict = iota
	cut
	// report は、対訳に触れているが、機械では直せない行。
	report
)

// excludedPrefixes は、走査から外すフォルダ。生成物と依存物は、撤去の後に作り直すか、もともと対象ではない。
var excludedPrefixes = []string{
	"vendor/",
	"node_modules/",
	".git/",
	"tmp/",
	"graphify-out/",
	"docs/portal/guides/",
	"docs/coverage/",
	"docs/db-schema/",
	"docs/godoc/",
}

// labelPhrases は、参照を外した跡に残ってよい言語の名前。長い順に並べる。
// `English` を先に外すと、`English canonical` の `canonical` だけが残る。
var labelPhrases = []string{
	"English canonical",
	"English",
	"Japanese",
	"日本語版",
	"日本語",
	"英語版",
}

// noticePhrases は、対訳が在ることを述べる注記に現れる語。英語と日本語で対になるようにそろえる。
var noticePhrases = []string{
	"日本語訳",
	"参考訳",
	"対訳",
	"翻訳",
	"同期",
	"sibling",
	"日本語参考訳",
	"英語正本",
	"英語正典",
	"英語 canonical",
	"英語版",
	"canonical",
	"Japanese reference translation",
	"Japanese translation",
	"Japanese version",
	"translation in sync",
	"re-sync",
}

var (
	// inlineLink は、Markdown のリンク。括弧の中は 1,024 文字まで。1 つの繰り返しは 1,000 回までしか書けない。
	inlineLink          = regexp.MustCompile(`\[[^\]]{0,256}\]\([^)]{0,1000}[^)]{0,24}\)`)
	referenceDefinition = regexp.MustCompile(`^` + space.Class + `*\[[^\]]+\]:` + space.Class + `*([^` + space.Chars + `]+)`)
	bareMention         = regexp.MustCompile(mentionClass + `{1,256}\.md`)
	translationMention  = regexp.MustCompile(`(` + mentionClass + `{1,256})\.ja\.md`)
	urlScheme           = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]{0,32}:`)
)

// verdict は、残る本文の 1 行をどうするか。
type verdict int

// prose は、機械では直せず、宣言も無かった行。
type prose struct {
	file string
	line int
	text string
}

// redactor は、残る本文から、消えた側への参照を落とす。
type redactor struct {
	// file は、撤去した後のパス。報告に使う。
	file string
	// removed は、リンク先が消えた側を指すかを答える。
	removed func(target string) bool
	// declared は、落とすと宣言した行。前後の空白を除いて比べる。
	declared []string
	// vanished は、リンクを除いた行が、消える対訳に触れているかを答える。
	vanished func(line string) bool
}

// redact は、参照を落とした本文と、機械では直せない行を返す。
func (r redactor) redact(content string) (string, []prose) {
	var (
		kept       []string
		unresolved []prose
		justCut    bool
	)

	for i, line := range strings.Split(content, "\n") {
		judged := r.judge(line)
		if judged == cut {
			justCut = true

			continue
		}

		if judged == report {
			unresolved = append(unresolved, prose{file: r.file, line: i + 1, text: line})
		}

		// 落とした行の前後の空行が続かないように、片方だけを残す。
		if justCut && isBlank(line) && (len(kept) == 0 || isBlank(kept[len(kept)-1])) {
			continue
		}

		kept = append(kept, line)
		justCut = false
	}

	return strings.Join(kept, "\n"), unresolved
}

func (r redactor) judge(line string) verdict {
	if slices.Contains(r.declared, space.Trim(line)) {
		return cut
	}

	if definition := referenceDefinition.FindStringSubmatch(line); definition != nil {
		if r.removed(definition[1]) {
			return cut
		}

		return keep
	}

	stripped := stripLinks(line, r.removed)
	unlinked := stripped != line

	switch {
	case !unlinked && !r.vanished(stripLinks(line, anyTarget)):
		return keep
	case unlinked && isNavigationOnly(stripped), isTranslationNotice(line):
		return cut
	default:
		return report
	}
}

// isScanTarget は、file が、参照を落とす対象の Markdown かを返す。
func isScanTarget(file string) bool {
	return strings.HasSuffix(file, ".md") && !isExcluded(file)
}

func isExcluded(file string) bool {
	return slices.ContainsFunc(excludedPrefixes, func(prefix string) bool { return strings.HasPrefix(file, prefix) })
}

// canonicalOf は、対訳 `<name>.ja.md` の正本 `<name>.md` を返す。対訳でなければ、そのまま返す。
func canonicalOf(file string) string {
	name, found := strings.CutSuffix(file, translationSuffix)
	if !found {
		return file
	}

	return name + ".md"
}

// translationsIn は、files のうち対訳のものを返す。正本が無い対訳も含める。
func translationsIn(files []string) []string {
	var translations []string

	for _, file := range files {
		if strings.HasSuffix(file, translationSuffix) && isScanTarget(file) {
			translations = append(translations, file)
		}
	}

	return translations
}

// stripLinks は、行き先が removed に当たるリンクを、文字ごと取り除く。
func stripLinks(line string, removed func(target string) bool) string {
	return inlineLink.ReplaceAllStringFunc(line, func(link string) string {
		_, inside, _ := strings.Cut(link, "](")
		if removed(hrefOf(strings.TrimSuffix(inside, ")"))) {
			return ""
		}

		return link
	})
}

func anyTarget(string) bool { return true }

func noTarget(string) bool { return false }

// hrefOf は、リンクの括弧の中から行き先だけを取り出す。行き先の後には、空白で区切った題が続くことがある。
func hrefOf(inside string) string {
	trimmed := space.Trim(inside)
	if end := strings.IndexFunc(trimmed, space.Is); end >= 0 {
		return trimmed[:end]
	}

	return trimmed
}

// namesAnyTranslation は、対訳の名前が 1 つでも在るかを返す。
func namesAnyTranslation(line string) bool {
	return slices.ContainsFunc(bareMention.FindAllString(line, -1), func(target string) bool {
		return strings.HasSuffix(target, translationSuffix)
	})
}

// describesAPair は、対訳を正本の名前へ変えた後に、意味が通らなくなる行かを返す。
// 正本と対訳を並べた行、`*.ja.md` のような形、名前の無い `.ja.md` が当たる。
// ほかの文書の対訳だけを名指す行は、名前を書き換えれば通じるので当たらない。
func describesAPair(line string) bool {
	targets := bareMention.FindAllString(line, -1)

	return slices.ContainsFunc(targets, func(target string) bool {
		if !strings.HasSuffix(target, translationSuffix) {
			return false
		}

		return strings.ContainsAny(target, "*?") || target == translationSuffix || slices.Contains(targets, canonicalOf(target))
	})
}

// isTranslationNotice は、対訳が在ることを述べる注記かを返す。対訳に触れている行にだけ使う。
func isTranslationNotice(line string) bool {
	return slices.ContainsFunc(noticePhrases, func(phrase string) bool { return strings.Contains(line, phrase) })
}

// isNavigationOnly は、リンクと区切りと言語の名前だけの行かを返す。
func isNavigationOnly(line string) bool {
	return isDecorationOnly(stripLinks(line, anyTarget))
}

// isDecorationOnly は、言語の名前と区切りの記号だけの行かを返す。
func isDecorationOnly(line string) bool {
	for _, phrase := range labelPhrases {
		line = strings.ReplaceAll(line, phrase, "")
	}

	return !strings.ContainsFunc(line, func(r rune) bool { return !strings.ContainsRune("|>-*:：、。", r) && !space.Is(r) })
}

// rewriteTranslationLinks は、対訳の名前を正本の名前へ書き換える。
func rewriteTranslationLinks(content string) string {
	return translationMention.ReplaceAllString(content, "${1}.md")
}

// stripLeadingTranslationNote は、冒頭の引用が正本の名前に触れていれば、対訳の注記とみなして落とす。
// 本文の中の引用は、正本に触れているだけのことがあるので落とさない。
func stripLeadingTranslationNote(content, canonicalName string) string {
	lines := strings.Split(content, "\n")
	head := 0

	if lines[0] == "---" {
		closing := slices.Index(lines[1:], "---")
		if closing < 0 {
			return content
		}

		head = closing + 2 //nolint:mnd // 先頭の `---` と閉じる `---` の 2 行
	}

	start := skipLines(lines, head, isBlank)
	end := skipLines(lines, start, isQuote)

	if end == start || !strings.Contains(strings.Join(lines[start:end], "\n"), canonicalName) {
		return content
	}

	return strings.Join(slices.Delete(lines, start, skipLines(lines, end, isBlank)), "\n")
}

// skipLines は、from から match の行を飛ばした位置を返す。
func skipLines(lines []string, from int, match func(string) bool) int {
	for from < len(lines) && match(lines[from]) {
		from++
	}

	return from
}

func isBlank(line string) bool { return space.Trim(line) == "" }

func isQuote(line string) bool {
	return strings.HasPrefix(strings.TrimLeftFunc(line, space.Is), ">")
}

// transplantFrontmatter は、正本のフロントマターを対訳の先頭へ移す。対訳が既に持っていれば、対訳のものを残す。
// 移さないと、スキルの対訳を正本の名前にしたときに、スキルとして読み込まれなくなる。
func transplantFrontmatter(canonical, translation string) string {
	block := frontmatterOf(canonical)
	if block == "" || frontmatterOf(translation) != "" {
		return translation
	}

	return block + "\n" + strings.TrimLeft(translation, "\n")
}

// frontmatterOf は、フロントマターを区切りの行ごと返す。無ければ空を返す。
func frontmatterOf(content string) string {
	const opening, closing = "---\n", "\n---\n"

	body, found := strings.CutPrefix(content, opening)
	if !found {
		return ""
	}

	block, _, found := strings.Cut(body, closing)
	if !found {
		return ""
	}

	return opening + block + closing
}

// resolveTarget は、dir のファイルに書かれた参照を、リポジトリの直下からのパスにする。
// 外部の URL と、同じ文書の中を指す参照は、空を返す。
func resolveTarget(target, dir string) string {
	if at := strings.IndexAny(target, "#?"); at >= 0 {
		target = target[:at]
	}

	if target == "" || urlScheme.MatchString(target) {
		return ""
	}

	resolved := path.Join(dir, target)
	if strings.HasSuffix(target, "/") {
		return resolved + "/"
	}

	return resolved
}

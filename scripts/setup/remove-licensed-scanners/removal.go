package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/space"
)

// needleRunes は、誤りの文に出す宣言の長さの上限。
const needleRunes = 80

var (
	// errMissingDeclaration は、取り除くと宣言した文字列が本文に無いことを表す。
	errMissingDeclaration = xerrors.New("宣言した文字列が本文にありません")
	// errMalformedHeading は、宣言した見出しが Markdown の見出しの形でないことを表す。
	errMalformedHeading = xerrors.New("宣言した見出しが Markdown の見出しではありません")
)

var (
	pinLine = regexp.MustCompile(`^"([^"]+)"` + space.Class + `*=`)
	heading = regexp.MustCompile(`^(#+)` + space.Class)
)

// declarationError は、宣言と本文の食い違い。
type declarationError struct {
	reason  error
	message string
}

// Error は、直す場所が分かる文を返す。
func (e *declarationError) Error() string { return e.message }

// Unwrap は、食い違いの種類を返す。
func (e *declarationError) Unwrap() error { return e.reason }

// transformer は、宣言を本文に当てる方法。
type transformer func(declared edits, content string) (string, error)

// removals は、宣言を 1 つずつ取り除く処理を、当てる順で返す。
func (e edits) removals() []func(content string) (string, error) {
	removals := make([]func(content string) (string, error), 0, len(e.headings)+len(e.blocks)+len(e.fragments))

	for _, declared := range e.headings {
		removals = append(removals, func(content string) (string, error) {
			return removeSection(content, declared, e.file)
		})
	}

	for _, declared := range e.blocks {
		removals = append(removals, func(content string) (string, error) {
			return removeExact(content, declared, e.file, "行")
		})
	}

	for _, declared := range e.fragments {
		removals = append(removals, func(content string) (string, error) {
			return removeExact(content, declared, e.file, "語句")
		})
	}

	return removals
}

// apply は、宣言した文字列を content から取り除く。1 つでも本文に無ければ失敗する。
func (e edits) apply(content string) (string, error) {
	for _, remove := range e.removals() {
		next, err := remove(content)
		if err != nil {
			return "", err
		}

		content = next
	}

	return content, nil
}

// attempt は、宣言した文字列のうち本文に在るものだけを content から取り除いた結果。
type attempt struct {
	content  string
	declared int
	missed   int
	// firstMissing は、本文に無かった最初の宣言。すべて在れば nil。
	firstMissing error
}

// try は、宣言した文字列を content から取り除いてみる。
func (e edits) try(content string) (attempt, error) {
	removals := e.removals()
	result := attempt{content: content, declared: len(removals)}

	for _, remove := range removals {
		next, err := remove(result.content)

		switch {
		case err == nil:
			result.content = next
		case !xerrors.Is(err, errMissingDeclaration):
			return attempt{}, err
		default:
			result.missed++

			if result.firstMissing == nil {
				result.firstMissing = err
			}
		}
	}

	return result, nil
}

// applyUnlessRemoved は、宣言した文字列を content から取り除く。どれも本文に無ければ、撤去済みとみなして
// content をそのまま返す。一部だけが無ければ失敗する。
func (e edits) applyUnlessRemoved(content string) (string, error) {
	result, err := e.try(content)
	if err != nil {
		return "", err
	}

	if result.missed > 0 && result.missed < result.declared {
		return "", result.firstMissing
	}

	return result.content, nil
}

// withoutDeclared は、本文 docs から、1 つの製品の宣言 declared を取り除いた写しを返す。
// どの文書にも宣言が無ければ、撤去済みとみなして docs をそのまま返す。一部だけが無ければ失敗する。
func withoutDeclared(docs map[string]string, declared []edits) (map[string]string, error) {
	var (
		firstMissing  error
		total, missed int
	)

	next := maps.Clone(docs)

	for _, entry := range declared {
		content, ok := next[entry.file]
		if !ok {
			continue
		}

		result, err := entry.try(content)
		if err != nil {
			return nil, err
		}

		next[entry.file] = result.content
		total += result.declared
		missed += result.missed

		if firstMissing == nil {
			firstMissing = result.firstMissing
		}
	}

	switch missed {
	case 0:
		return next, nil
	case total:
		return docs, nil
	default:
		return nil, firstMissing
	}
}

// isPinReferenced は、key の `owner/repo` を contents のどれかが使っているかを返す。サブパスを付けた参照も含む。
func isPinReferenced(key string, contents []string) bool {
	repo, _, _ := strings.CutLast(key, "@")

	return slices.ContainsFunc(contents, func(content string) bool {
		return strings.Contains(content, "uses: "+repo)
	})
}

// removePins は、keys の行を pin の一覧から取り除く。
func removePins(content string, keys []string) string {
	lines := slices.DeleteFunc(strings.Split(content, "\n"), func(line string) bool {
		matched := pinLine.FindStringSubmatch(line)

		return matched != nil && slices.Contains(keys, matched[1])
	})

	return strings.Join(lines, "\n")
}

// removeExact は、needle と完全に一致する最初の 1 か所を取り除く。
func removeExact(content, needle, file, kind string) (string, error) {
	before, after, found := strings.Cut(content, needle)
	if !found {
		return "", missing(file, kind, needle)
	}

	return before + after, nil
}

// removeSection は、見出し declared から、同じか上の段の次の見出しの手前までを取り除く。
// 見出しの手前の空行は残す。
func removeSection(content, declared, file string) (string, error) {
	level := headingLevel(declared)
	if level == 0 {
		return "", &declarationError{
			reason:  errMalformedHeading,
			message: file + ": 宣言した見出しが Markdown の見出しではありません: " + declared,
		}
	}

	lines := strings.Split(content, "\n")

	start := slices.Index(lines, declared)
	if start < 0 {
		return "", missing(file, "見出し", declared)
	}

	end := len(lines)
	if next := slices.IndexFunc(lines[start+1:], func(line string) bool {
		found := headingLevel(line)

		return found > 0 && found <= level
	}); next >= 0 {
		end = start + 1 + next
	}

	return strings.Join(slices.Delete(lines, start, end), "\n"), nil
}

// headingLevel は、line が Markdown の見出しなら段を、違えば 0 を返す。
func headingLevel(line string) int {
	matched := heading.FindStringSubmatch(line)
	if matched == nil {
		return 0
	}

	return len(matched[1])
}

func missing(file, kind, needle string) error {
	shown := []rune(space.Trim(needle))

	return &declarationError{
		reason: errMissingDeclaration,
		message: file + ": 宣言した" + kind + "が見つかりません（このファイルが変更された可能性があります）: " +
			string(shown[:min(len(shown), needleRunes)]),
	}
}

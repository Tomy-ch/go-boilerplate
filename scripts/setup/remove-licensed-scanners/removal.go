package main

import (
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

// apply は、宣言した文字列を content から取り除く。1 つでも本文に無ければ失敗する。
func (e edits) apply(content string) (string, error) {
	for _, declared := range e.headings {
		next, err := removeSection(content, declared, e.file)
		if err != nil {
			return "", err
		}

		content = next
	}

	for _, declared := range e.blocks {
		next, err := removeExact(content, declared, e.file, "行")
		if err != nil {
			return "", err
		}

		content = next
	}

	for _, declared := range e.fragments {
		next, err := removeExact(content, declared, e.file, "語句")
		if err != nil {
			return "", err
		}

		content = next
	}

	return content, nil
}

func applyAll(content string, declared []edits) (string, error) {
	for _, entry := range declared {
		next, err := entry.apply(content)
		if err != nil {
			return "", err
		}

		content = next
	}

	return content, nil
}

// isPinReferenced は、key の `owner/repo` を contents のどれかが使っているかを返す。
// `uses:` はサブパスを付けて書けるので、版を外して探す。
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
// 見出しの手前の空行は残す。前の段落との区切りなので、続く 2 節を取り除いても区切りが無くならない。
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

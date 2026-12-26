// Package markers は、撤去の印で囲まれた行を取り除く。
//
// 印はコメント（`//` `#` `%%` `<!--` のいずれか）に書く。コメント記号の無い同じ文字列は、
// 文字列リテラルや本文の説明とみなして触らない。
package markers

import (
	"regexp"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/space"
)

type replaceState int

const (
	outside replaceState = iota
	active
	substitute
)

const (
	hashSubstituteGroup = 4
	htmlSubstituteGroup = 6
)

var (
	// ErrNestedReplace は、置換の区間の中で別の置換が始まったことを表す。
	ErrNestedReplace = xerrors.New("置換の区間が入れ子になっています")
	// ErrReplaceNotBegun は、始まっていない置換を切り替えるか閉じようとしたことを表す。
	ErrReplaceNotBegun = xerrors.New("置換の始まりがありません")
	// ErrReplaceNotEnded は、置換の区間が閉じていないことを表す。
	ErrReplaceNotEnded = xerrors.New("置換の終わりがありません")
	// ErrBlockNotBegun は、始まっていない区間を閉じようとしたことを表す。
	ErrBlockNotBegun = xerrors.New("区間の始まりがありません")
	// ErrBlockNotEnded は、区間が閉じていないことを表す。
	ErrBlockNotEnded = xerrors.New("区間の終わりがありません")
	// ErrNotSubstitute は、差し替え側に退避コメントでない行があることを表す。
	ErrNotSubstitute = xerrors.New("退避コメントの形をしていません")
)

var (
	// 引用と空行の判定に使う空白は space.Class、字下げは半角の空白とタブだけ。
	quoteLine         = regexp.MustCompile(`^` + space.Class + `*>`)
	substituteContent = regexp.MustCompile(
		`^([ \t]*)(?:(?://|#|%%)[ \t]*=[ \t]?([^\n\r\x{2028}\x{2029}]*)|<!--[ \t]*=[ \t]?([^\n\r\x{2028}\x{2029}]*)-->)$`)
)

// SyntaxError は、印の書き方の誤り。errors.Is で原因を見分けられる。
type SyntaxError struct {
	reason  error
	message string
}

// Error は、直す場所が分かる文を返す。
func (e *SyntaxError) Error() string { return e.message }

// Unwrap は、誤りの原因を返す。
func (e *SyntaxError) Unwrap() error { return e.reason }

// Result は、取り除いた後の本文と、取り除いた行数（印の行を含む）。
type Result struct {
	Content string
	Removed int
}

type patterns struct {
	blockBegin   *regexp.Regexp
	blockEnd     *regexp.Regexp
	line         *regexp.Regexp
	replaceBegin *regexp.Regexp
	replaceWith  *regexp.Regexp
	replaceEnd   *regexp.Regexp
}

type scanner struct {
	marker   string
	patterns patterns
	depth    int
	replace  replaceState
}

type sink struct {
	out           []string
	removed       int
	cutJustBefore bool
}

// Strip は、marker の区間（begin 〜 end）と、行末に marker の line を持つ行を取り除く。
// 置換の区間（replace-begin 〜 replace-with 〜 replace-end）は、前半を取り除き、後半の
// 退避コメントを本文に戻す。対応の取れない印と、退避コメントの形をしていない行は SyntaxError になる。
func Strip(content, marker string) (Result, error) {
	scan := scanner{marker: marker, patterns: compile(marker)}

	var result sink

	for line := range strings.SplitSeq(content, "\n") {
		output, kept, err := scan.resolve(line)
		if err != nil {
			return Result{}, err
		}

		if kept {
			result.keep(output)
		} else {
			result.cut()
		}
	}

	if err := scan.finish(); err != nil {
		return Result{}, err
	}

	return Result{Content: strings.Join(result.out, "\n"), Removed: result.removed}, nil
}

func compile(marker string) patterns {
	pattern := func(suffix string) *regexp.Regexp {
		return regexp.MustCompile(`(?://|#|%%|<!--)` + space.Class + `*` + regexp.QuoteMeta(marker) + `:` + suffix + `\b`)
	}

	return patterns{
		blockBegin:   pattern("begin"),
		blockEnd:     pattern("end"),
		line:         pattern("line"),
		replaceBegin: pattern("replace-begin"),
		replaceWith:  pattern("replace-with"),
		replaceEnd:   pattern("replace-end"),
	}
}

func (s *scanner) resolve(line string) (output string, kept bool, err error) {
	if matched, err := s.replaceMarker(line); matched || err != nil {
		return "", false, err
	}

	switch s.replace {
	case active:
		return "", false, nil
	case substitute:
		output, err := s.uncomment(line)

		return output, err == nil, err
	case outside:
	}

	if matched, err := s.blockMarker(line); matched || err != nil {
		return "", false, err
	}

	if s.depth > 0 || s.patterns.line.MatchString(line) {
		return "", false, nil
	}

	return line, true, nil
}

func (s *scanner) replaceMarker(line string) (bool, error) {
	switch {
	case s.patterns.replaceBegin.MatchString(line):
		if s.replace != outside {
			return false, s.fail(ErrNestedReplace, s.marker+":replace ブロックは入れ子にできません。")
		}

		s.replace = active
	case s.patterns.replaceWith.MatchString(line):
		if s.replace != active {
			return false, s.unmatched(ErrReplaceNotBegun, "replace-with", "replace-begin", "がありません。")
		}

		s.replace = substitute
	case s.patterns.replaceEnd.MatchString(line):
		if s.replace == outside {
			return false, s.unmatched(ErrReplaceNotBegun, "replace-end", "replace-begin", "がありません。")
		}

		s.replace = outside
	default:
		return false, nil
	}

	return true, nil
}

func (s *scanner) blockMarker(line string) (bool, error) {
	switch {
	case s.patterns.blockBegin.MatchString(line):
		s.depth++
	case s.patterns.blockEnd.MatchString(line):
		if s.depth == 0 {
			return false, s.unmatched(ErrBlockNotBegun, "end", "begin", "が見つかりません。")
		}

		s.depth--
	default:
		return false, nil
	}

	return true, nil
}

func (s *scanner) uncomment(line string) (string, error) {
	at := substituteContent.FindStringSubmatchIndex(line)
	if at == nil {
		return "", s.fail(ErrNotSubstitute, s.marker+
			":replace-with 〜 replace-end の行は // = / # = / %% = / <!-- = --> のいずれかで書いてください: "+line)
	}

	indent := line[at[2]:at[3]]

	if at[hashSubstituteGroup] >= 0 {
		return indent + line[at[hashSubstituteGroup]:at[hashSubstituteGroup+1]], nil
	}

	return indent + space.TrimRight(line[at[htmlSubstituteGroup]:at[htmlSubstituteGroup+1]]), nil
}

func (s *scanner) finish() error {
	if s.depth > 0 {
		return s.unmatched(ErrBlockNotEnded, "begin", "end", "が見つかりません。")
	}

	if s.replace != outside {
		return s.unmatched(ErrReplaceNotEnded, "replace-begin", "replace-end", "が見つかりません。")
	}

	return nil
}

func (s *scanner) unmatched(reason error, found, missing, ending string) error {
	return s.fail(reason, s.marker+":"+found+" に対応する "+s.marker+":"+missing+" "+ending)
}

func (*scanner) fail(reason error, message string) error {
	return &SyntaxError{reason: reason, message: message}
}

func (s *sink) cut() {
	s.removed++
	s.cutJustBefore = true
}

// keep は 1 行を残す。取り除いた跡の継ぎ目でだけ、重なった空行を 1 つにし、引用どうしの間の
// 空行を引用の段落区切り（`>`）に替える。
func (s *sink) keep(line string) {
	if s.cutJustBefore && space.Trim(s.last(1)) == "" {
		if space.Trim(line) == "" {
			s.removed++

			return
		}

		if quoteLine.MatchString(line) && quoteLine.MatchString(s.last(2)) { //nolint:mnd // 空行の 1 つ前
			s.out[len(s.out)-1] = ">"
		}
	}

	s.out = append(s.out, line)
	s.cutJustBefore = false
}

func (s *sink) last(n int) string {
	if len(s.out) < n {
		return ""
	}

	return s.out[len(s.out)-n]
}

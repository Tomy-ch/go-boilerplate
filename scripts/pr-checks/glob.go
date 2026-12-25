package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	anyDirectories = "**/"
	anyCharacters  = "**"
)

var classRe = regexp.MustCompile(`^\[([A-Za-z0-9-]+)\]`)

type pattern struct {
	re      *regexp.Regexp
	negated bool
}

type filter []pattern

type token struct {
	expr       string
	size       int
	repeatable bool
}

func compileFilter(raws []string) (filter, error) {
	compiled := make(filter, 0, len(raws))
	positive := false
	for _, raw := range raws {
		p, err := compilePattern(raw)
		if err != nil {
			return nil, err
		}
		positive = positive || !p.negated
		compiled = append(compiled, p)
	}
	if !positive {
		return nil, &detailError{errPattern, "! の付かないパターンが 1 つ以上要ります"}
	}
	return compiled, nil
}

func (f filter) matches(name string) bool {
	selected := false
	for _, p := range f {
		if p.re.MatchString(name) {
			selected = !p.negated
		}
	}
	return selected
}

// compilePattern は、GitHub の paths フィルタの書き方のうち解釈が定まるものだけを受け付ける。
// 定まらないものを通すと、起動しない検査を待つべき検査と数え違える。
func compilePattern(raw string) (pattern, error) {
	body, negated := strings.CutPrefix(raw, "!")
	if body == "" {
		return pattern{}, &detailError{errPattern, "空のパターン"}
	}
	var expr strings.Builder
	repeatable := false
	for i := 0; i < len(body); {
		t, ok := nextToken(body, i, repeatable)
		if !ok {
			return pattern{}, &detailError{errPattern, raw}
		}
		expr.WriteString(t.expr)
		i += t.size
		repeatable = t.repeatable
	}
	re, err := regexp.Compile(`(?s)\A` + expr.String() + `\z`)
	if err != nil {
		return pattern{}, &detailError{errPattern, raw}
	}
	return pattern{re: re, negated: negated}, nil
}

func nextToken(body string, i int, repeatable bool) (token, bool) {
	rest := body[i:]
	switch {
	case strings.HasPrefix(rest, anyDirectories) && (i == 0 || body[i-1] == '/'):
		return token{expr: `(?:.*/)?`, size: len(anyDirectories)}, true
	case strings.HasPrefix(rest, anyCharacters):
		return token{expr: `.*`, size: len(anyCharacters)}, true
	case rest[0] == '*':
		return token{expr: `[^/]*`, size: 1}, true
	case rest[0] == '?' || rest[0] == '+':
		return token{expr: rest[:1], size: 1}, repeatable
	case rest[0] == '[':
		class := classRe.FindString(rest)
		return token{expr: class, size: len(class), repeatable: true}, class != ""
	case rest[0] == '\\' || rest[0] == ']':
		return token{}, false
	default:
		r, size := utf8.DecodeRuneInString(rest)
		return token{expr: regexp.QuoteMeta(string(r)), size: size, repeatable: true}, true
	}
}

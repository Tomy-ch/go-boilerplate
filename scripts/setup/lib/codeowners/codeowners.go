// Package codeowners は、CODEOWNERS の 1 行を読み取る。
package codeowners

import (
	"regexp"
	"strings"

	"go-boilerplate/scripts/setup/lib/space"
)

const (
	// Unowned は、所有者を持たない行。空行、コメント、パターンだけの行が当たる。
	Unowned Kind = iota
	// Owned は、所有者を持つルールの行。
	Owned
	// Unreadable は、所有者を読み取れない行。
	Unreadable
)

const (
	pattern = `(?:\\.|[^\\` + space.Chars + `])+`
	owner   = `(?:@[^` + space.Chars + `]+|[^@#` + space.Chars + `][^@` + space.Chars + `]*@[^` + space.Chars + `]+)`
	comment = `#[^\n\r\x{2028}\x{2029}]*`
)

var (
	ownedLine   = regexp.MustCompile(`^([ \t]*` + pattern + `[ \t]+)(` + owner + `(?:[ \t]+` + owner + `)*)([ \t]+` + comment + `)?[ \t]*$`)
	unownedLine = regexp.MustCompile(`^[ \t]*` + pattern + `(?:[ \t]+` + comment + `)?[ \t]*$`)
)

// Kind は、行の種類。
type Kind int

// Rule は、所有者を持つルールの行を、所有者の前後で分けたもの。
type Rule struct {
	Head   string
	Owners []string
	Tail   string
}

// Parse は、改行を含まない 1 行を読み取る。Rule は、Owned のときだけ値を持つ。
func Parse(line string) (Rule, Kind) {
	trimmed := space.Trim(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || unownedLine.MatchString(line) {
		return Rule{}, Unowned
	}

	matched := ownedLine.FindStringSubmatch(line)
	if matched == nil {
		return Rule{}, Unreadable
	}

	return Rule{Head: matched[1], Owners: strings.Fields(matched[2]), Tail: matched[3]}, Owned
}

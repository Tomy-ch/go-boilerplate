// Package space は、撤去の印と宣言の読み取りで空白とみなす文字を定義する。
//
// 正規表現の `\s` は ASCII の空白にしか当たらず、unicode.IsSpace は BOM を含まない。
package space

import (
	"slices"
	"strings"
	"unicode"
)

const (
	// Chars は、空白の文字を並べた、正規表現の文字クラスの中身。空白以外に当てるときは `[^` と `]` で囲む。
	Chars = `\t\n\v\f\r\p{Zs}\x{2028}\x{2029}\x{FEFF}`
	// Class は、空白 1 文字に当たる正規表現の文字クラス。
	Class = `[` + Chars + `]`
)

var controls = []rune{'\t', '\n', '\v', '\f', '\r', '\u2028', '\u2029', '\uFEFF'}

// Is は、r が空白かを返す。
func Is(r rune) bool {
	return slices.Contains(controls, r) || unicode.Is(unicode.Zs, r)
}

// Trim は、s の両端の空白を落とす。
func Trim(s string) string {
	return strings.TrimFunc(s, Is)
}

// TrimRight は、s の末尾の空白を落とす。
func TrimRight(s string) string {
	return strings.TrimRightFunc(s, Is)
}

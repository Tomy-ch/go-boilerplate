package event

import (
	"slices"
	"strings"
	"unicode"
)

// commandMessageMark は、コマンドの行の書き出し。発話が引用することもあるため、書き出しとしてだけ調べる。
const commandMessageMark = "<command-message>"

var (
	// injectedMarkers は、IsInjected が本文のどこにあっても注入とみなす目印。
	injectedMarkers = []string{
		"<task-notification>",
		"<local-command-caveat>",
		"<command-name>",
		"<system-reminder>",
		"This session is being continued from a previous conversation",
	}
	// injectedPrefixes は、本文の書き出しにあるときだけ注入とみなす目印。
	injectedPrefixes = []string{
		"<bash-input>",
		"<bash-stdout>",
		"<bash-stderr>",
		"<local-command-stdout>",
		"<local-command-stderr>",
		"[Subagent hand-back]",
		"Another Claude session sent a message:",
	}
)

// IsHumanPrompt は、発話を人の発話として数えるかを返します。人の入力でないと記録された発話は除きます。人の入力と
// 記録されていれば、本文が注入かコマンドの目印で始まるときだけ除きます。どちらとも記録が無ければ、IsInjected が真に
// なる本文を除きます。本文の無い発話は、記録だけで決めます。
func (e Event) IsHumanPrompt() bool {
	if e.Kind != KindPrompt || (e.Human != nil && !*e.Human) {
		return false
	}

	if e.Text == nil {
		return true
	}

	if e.Human == nil {
		return !IsInjected(*e.Text)
	}

	return !startsInjected(*e.Text)
}

// IsInjected は、ハーネスが差し込んだ本文の目印があるかどうかを返します。目印には、先頭だけで見るものがあります。
func IsInjected(text string) bool {
	return hasAnyPrefix(trimStart(text), injectedPrefixes) ||
		slices.ContainsFunc(injectedMarkers, func(marker string) bool { return strings.Contains(text, marker) })
}

// startsInjected は、本文が注入かコマンドの目印で始まるかどうかを返します。
func startsInjected(text string) bool {
	start := trimStart(text)

	return hasAnyPrefix(start, injectedMarkers) || hasAnyPrefix(start, injectedPrefixes) || strings.HasPrefix(start, commandMessageMark)
}

func hasAnyPrefix(text string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(text, prefix) })
}

func trimStart(text string) string {
	return strings.TrimLeftFunc(text, unicode.IsSpace)
}

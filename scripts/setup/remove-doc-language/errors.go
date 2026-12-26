package main

import (
	"fmt"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/space"
)

var (
	// errLanguage は、残す言語の指定が無いか、知らない値であることを表す。
	errLanguage = xerrors.New("--lang に en / ja / both のいずれかを指定してください。")
	// errUnresolvedProse は、宣言の無い、機械では畳めない文が在ることを表す。
	errUnresolvedProse = xerrors.New("機械では畳めない文があります")
	// errStaleReplacement は、差し替えの宣言が本文に当たらないことを表す。
	errStaleReplacement = xerrors.New("差し替えの宣言が本文に当たりません")
)

// planError は、撤去を始めずに止めた理由と、直す場所の一覧。
type planError struct {
	reason  error
	message string
}

// Error は、直し方と、直す場所の一覧を返す。
func (e *planError) Error() string { return e.message }

// Unwrap は、止めた理由を返す。
func (e *planError) Unwrap() error { return e.reason }

func unresolvedError(found []prose) error {
	lines := []string{
		fmt.Sprintf("対訳規約を説明している散文が %d 件あり、機械的には畳めません。", len(found)),
		"撤去を中止しました（1 ファイルも書き換えていません）。",
		"",
		"それぞれの箇所へ doc-pair マーカーを入れるか、manifest.go の",
		"declaredLines へ完全一致で宣言してから再実行してください。",
		"",
	}

	lines = slices.Grow(lines, len(found))
	for _, line := range found {
		lines = append(lines, fmt.Sprintf("  %s:%d  %s", line.file, line.line, space.Trim(line.text)))
	}

	return &planError{reason: errUnresolvedProse, message: strings.Join(lines, "\n")}
}

func staleError(stale []replacement) error {
	lines := []string{
		fmt.Sprintf("差し替えの宣言 %d 件が本文に当たりません。", len(stale)),
		"撤去を中止しました（1 ファイルも書き換えていません）。",
		"",
		"manifest.go の docReplacements を本文に合わせて直してください。",
		"空振りのまま進めると、差し替えたつもりの記述がそのまま作成先へ残ります。",
		"",
	}

	lines = slices.Grow(lines, len(stale))
	for _, declared := range stale {
		lines = append(lines, "  "+declared.file+": "+declared.from)
	}

	return &planError{reason: errStaleReplacement, message: strings.Join(lines, "\n")}
}

// Package lintreport は、workflow の検査が見つけた違反の持ち方、報告の書式、終了コードを 1 箇所へ集める。
//
// 読む側が同じ CI ログなので、検査ごとに書式や終了コードの意味が違うと、出力を機械で拾う側が
// 片方だけ壊れる。
package lintreport

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	exitOK = iota
	exitViolation
	exitNotInspected
)

// ErrViolation は、検査が違反を見つけ、その内容を報告し終えたことを表す。
var ErrViolation = xerrors.New("違反があります")

// Finding は違反 1 件。Line は 1 始まりで、その違反を直すために開く行。
type Finding struct {
	File    string
	Line    int
	Message string
}

// Format は、違反を渡された順に並べ、ファイルが変わるたびに見出しを付けた文字列を返す。
func Format(findings []Finding) string {
	var lines []string

	for i, finding := range findings {
		if i == 0 || finding.File != findings[i-1].File {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+finding.File)
		}
		lines = append(lines, "    :"+strconv.Itoa(finding.Line)+"  "+finding.Message)
	}

	return strings.Join(lines, "\n")
}

// Printf は w へ書式付きで書き、書けなければエラーを返す。
func Printf(w io.Writer, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return xerrors.Wrap(err, "write report")
	}

	return nil
}

// Finish は、検査の結果 err を終了コードへ変える。nil は 0、ErrViolation に当たるものは 1、それ以外は 2。
// 違反は報告済みなので何も書かず、それ以外の err だけを prefix に続けて stderr へ書く。
func Finish(stderr io.Writer, prefix string, err error) int {
	if err == nil {
		return exitOK
	}
	if xerrors.Is(err, ErrViolation) {
		return exitViolation
	}

	_ = Printf(stderr, "%s%v\n", prefix, err)

	return exitNotInspected
}

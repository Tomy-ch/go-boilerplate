// Package main は、撤去の印の行数が、固定した基準値から動いていないかを検査する。
//
// 発火してほしい印と、書き方を説明する例示の印は、同じ形をしていて見分けられない。例示が対象外の宣言から漏れると、
// 撤去がその区間を何も言わずに消す。例示を書けば行数が必ず増えるので、行数の動きを人に見せる。
package main

import (
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
)

var errMoved = xerrors.New("印の行数が基準値と違います")

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New("marker-baseline", stderr)
	write := flags.Bool("write", false, "基準値をいまの行数で書き直す")

	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	actual, err := markerbaseline.Scan(root)
	if err != nil {
		return err
	}

	name := filepath.Join(root, filepath.FromSlash(markerbaseline.File))

	if *write && !*dryRun {
		if err := markerbaseline.Write(name, actual); err != nil {
			return err
		}

		_, err = fmt.Fprintf(stdout, "✓ marker-baseline: %d ファイルで更新しました\n", len(actual))

		return xerrors.Wrap(err, "結果を書き出せません")
	}

	expected, err := markerbaseline.Read(name)
	if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return err
	}

	if moved := diff(actual, expected); len(moved) > 0 {
		return xerrors.Wrap(errMoved, fmt.Sprintf("%d 件\n  %s\n意図した変更なら go run ./scripts/lint/marker-baseline --write\n",
			len(moved), strings.Join(moved, "\n  ")))
	}

	_, err = fmt.Fprintf(stdout, "✓ marker-baseline: %d ファイル、差分なし\n", len(actual))

	return xerrors.Wrap(err, "結果を書き出せません")
}

func diff(actual, expected markerbaseline.Baseline) []string {
	var moved []string

	for _, rel := range slices.Sorted(maps.Keys(actual)) {
		before, known := expected[rel]

		switch {
		case !known:
			moved = append(moved, fmt.Sprintf(
				"マーカー行が現れました: %s（%d 行） — 本物のマーカーなら基準値へ、規約の例示なら撤去ツールの対象外の宣言へ", rel, actual[rel],
			))
		case before != actual[rel]:
			moved = append(moved, fmt.Sprintf("マーカー行数が変わりました: %s（%d → %d 行）", rel, before, actual[rel]))
		}
	}

	for _, rel := range slices.Sorted(maps.Keys(expected)) {
		if _, found := actual[rel]; !found {
			moved = append(moved, "マーカー行が無くなりました: "+rel+" — 基準値のほうが古い")
		}
	}

	return moved
}

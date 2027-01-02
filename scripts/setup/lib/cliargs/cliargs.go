// Package cliargs は、初期設定の道具の入口と、引数の読み取りを持つ。
package cliargs

import (
	"flag"
	"fmt"
	"io"
	"os"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"
)

// ErrCount は、位置引数の数が合わないことを表す。
var ErrCount = xerrors.New("引数の数が合いません")

// Tool は、道具の本体。root はリポジトリのルートの絶対パス。
type Tool func(root string, args []string, stdout, stderr io.Writer) error

// Main は、作業ディレクトリを含むリポジトリに対して tool を走らせ、終了コードを返す。
func Main(tool Tool, args []string, stdout, stderr io.Writer) int {
	root, err := currentRoot()
	if err == nil {
		err = tool(root, args, stdout, stderr)
	}

	if err == nil || xerrors.Is(err, flag.ErrHelp) {
		return 0
	}

	_, _ = fmt.Fprintf(stderr, "エラー: %v\n", err)

	return 1
}

func currentRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", xerrors.Wrap(err, "作業ディレクトリが分かりません")
	}

	return reporoot.From(dir)
}

// New は、--dry-run を備えたフラグの組を返す。使い方と誤りは output へ書く。
func New(name string, output io.Writer) (*flag.FlagSet, *bool) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(output)

	dryRun := flags.Bool("dry-run", false, "実際には書き込まず、変更内容のみ表示する")

	return flags, dryRun
}

// Parse は、args を flags で読み、count 個の位置引数を返す。フラグは位置引数の後ろにも置ける。
// 知らないフラグと、過不足のある位置引数は失敗になる。使い方を求められたときの誤りは flag.ErrHelp。
func Parse(flags *flag.FlagSet, args []string, count int) ([]string, error) {
	var values []string

	for {
		if err := flags.Parse(args); err != nil {
			return nil, xerrors.Wrap(err, "引数を読めません")
		}

		if flags.NArg() == 0 {
			break
		}

		values = append(values, flags.Arg(0))
		args = flags.Args()[1:]
	}

	if len(values) != count {
		return nil, xerrors.Wrap(ErrCount, fmt.Sprintf("必要な数 %d、渡された引数 %q", count, values))
	}

	return values, nil
}

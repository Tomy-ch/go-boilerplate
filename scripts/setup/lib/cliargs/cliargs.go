// Package cliargs は、初期設定の道具の引数を読む。
package cliargs

import (
	"flag"
	"fmt"
	"io"

	"go-boilerplate/pkg/xerrors"
)

// ErrCount は、位置引数の数が合わないことを表す。
var ErrCount = xerrors.New("引数の数が合いません")

// New は、--dry-run を備えたフラグの組を返す。使い方と誤りは output へ書く。
func New(name string, output io.Writer) (*flag.FlagSet, *bool) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(output)

	return flags, flags.Bool("dry-run", false, "実際には書き込まず、変更内容のみ表示する")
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

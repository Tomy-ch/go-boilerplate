// closed-loop は、打刻された開発の窓と、期間内のセッションの活動を報告します。
//
//	closed-loop report [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--transcripts <dir>] [--codex <dir>] [--json]
//	    打刻された窓のフェーズ区間と異常を標準出力に出す。セッションの記録は、--transcripts（Claude）か
//	    --codex（Codex）で置き場を渡したときだけ読む。期間は JST の日で両端を含み、既定は今日までの 8 日間。
//
// リポジトリの中なら、どこからでも実行できる。終了コードは、成功が 0、使い方の誤りが 2、それ以外の失敗（期間の誤りなど）が 1。
// 渡された記録に欠けがあっても 0 で終え、欠けの件数を報告に出す。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"
)

const (
	exitFailure = 1
	exitUsage   = 2
)

var (
	errUsage        = xerrors.New("使い方が誤っています（closed-loop report [flags]）")
	errMissingValue = xerrors.New("値がありません（- で始まる値は指定できません）")
)

// environment は、実行ごとに変わる外側の値です。
type environment struct {
	root   string
	now    time.Time
	runner exec.Runner
}

// reportOptions は、report の引数です。渡されなかった日付と置き場は nil です。
type reportOptions struct {
	from, to, transcripts, codex *string
	json                         bool
}

func main() {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "closed-loop: %v\n", err)
		os.Exit(exitFailure)
	}

	root, err := reporoot.From(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "closed-loop: %v\n", err)
		os.Exit(exitFailure)
	}

	env := environment{root: root, now: time.Now(), runner: exec.OS{}}
	if err := run(context.Background(), os.Args[1:], env, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "closed-loop: %v\n", err)

		if xerrors.Is(err, errUsage) {
			os.Exit(exitUsage)
		}

		os.Exit(exitFailure)
	}
}

// git は、リポジトリの直下で git を実行し、標準出力を返す関数を作ります。
func (e environment) git(ctx context.Context) func(args ...string) (string, error) {
	return func(args ...string) (string, error) {
		out, err := e.runner.Output(ctx, e.root, nil, "git", args)

		return string(out), err
	}
}

// run は、下位コマンドを実行します。引数の誤りは errUsage です。
func run(ctx context.Context, args []string, env environment, out io.Writer) error {
	if len(args) == 0 || args[0] != "report" {
		return errUsage
	}

	opts, err := parseReportOptions(args[1:])
	if err != nil {
		return err
	}

	return runReport(ctx, opts, env, out)
}

func parseReportOptions(args []string) (reportOptions, error) {
	var opts reportOptions

	flags := flag.NewFlagSet("report", flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	for name, value := range map[string]**string{
		"from": &opts.from, "to": &opts.to, "transcripts": &opts.transcripts, "codex": &opts.codex,
	} {
		flags.Func(name, "", func(v string) error {
			if strings.HasPrefix(v, "-") {
				return errMissingValue
			}

			*value = &v

			return nil
		})
	}

	flags.BoolVar(&opts.json, "json", false, "")

	if err := flags.Parse(args); err != nil {
		return reportOptions{}, xerrors.Wrap(errUsage, err.Error())
	}

	if flags.NArg() > 0 {
		return reportOptions{}, xerrors.Wrap(errUsage, flags.Arg(0))
	}

	return opts, nil
}

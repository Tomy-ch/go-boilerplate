// closed-loop は、打刻された開発の窓と期間内のセッションの活動、Feedback Issue を報告し、指定されれば Issue を統合します。
//
//	closed-loop report [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--transcripts <dir>] [--codex <dir>] [--json]
//	    打刻されたすべての窓のフェーズ区間と異常を、セッションの集計と併せて標準出力に出す。セッションの記録は、
//	    --transcripts（Claude）か --codex（Codex）で置き場を渡したときだけ読む。--from と --to はセッションにだけ効き、
//	    窓は絞らない。期間は JST の日で両端を含み、--to の既定は今日、--from の既定は --to の 7 日前。
//
//	closed-loop weekly [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--json]
//	    期間に作られた Feedback Issue を検討課題の順に並べる。閉じ方と着地後の再発は、期間の終わりまでの全件から出す。
//	    GitHub には書き込まない。期間は JST の完了した日で両端を含み、既定は直近に完了した月曜から日曜。
//	    --from だけなら前日まで、--to だけならその日までの 7 日間。
//	closed-loop weekly --consolidate
//	    開いていて改善案と分類のある Feedback Issue を claude に関心ごとへ分けさせ、統合 Issue を作って、根拠にした
//	    Issue を閉じる。終わっていない計画があれば、claude を呼ばずにその続きを進める。進められない所が残れば、理由を
//	    標準エラーに出して 1 で終える。強制終了でロックが残ると、消すまで失敗する。--json を併せると、統合せずに集計を出す。
//	closed-loop weekly --consolidation-status
//	    保存した計画の進み具合と、残っているロックを出す。ほかの指定より優先する。
//
// リポジトリの中なら、どこからでも実行できる。終了コードは、成功が 0、使い方の誤りが 2、それ以外の失敗（期間の誤りなど）が 1。
// report は、渡された記録に欠けがあっても 0 で終え、欠けの件数を報告に出す。weekly の集計は、Issue の一覧を読み切れないか、
// 閉じた理由の無い Issue があれば 1 で終える。PR の時刻だけを読めなければ、そう示して 0 で終える。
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
	errUsage        = xerrors.New("使い方が誤っています（closed-loop report|weekly [flags]）")
	errMissingValue = xerrors.New("値がありません（- で始まる値は指定できません）")
)

// environment は、実行ごとに変わる外側の値です。
type environment struct {
	root   string
	now    time.Time
	runner exec.Runner
	feed   feeder
	errOut io.Writer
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

	env := environment{root: root, now: time.Now(), runner: exec.OS{}, feed: feed, errOut: os.Stderr}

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
	if len(args) == 0 {
		return errUsage
	}

	switch args[0] {
	case "report":
		opts, err := parseReportOptions(args[1:])
		if err != nil {
			return err
		}

		return runReport(ctx, opts, env, out)
	case "weekly":
		opts, err := parseWeeklyOptions(args[1:])
		if err != nil {
			return err
		}

		return runWeekly(ctx, opts, env, out)
	default:
		return errUsage
	}
}

// reportOptions は、report の引数です。渡されなかった日付と置き場は nil です。
type reportOptions struct {
	from, to, transcripts, codex *string
	json                         bool
}

func parseReportOptions(args []string) (reportOptions, error) {
	var opts reportOptions

	flags := flag.NewFlagSet("report", flag.ContinueOnError)
	optionalString(flags, "from", &opts.from)
	optionalString(flags, "to", &opts.to)
	optionalString(flags, "transcripts", &opts.transcripts)
	optionalString(flags, "codex", &opts.codex)
	flags.BoolVar(&opts.json, "json", false, "")

	return opts, parseFlags(flags, args)
}

// optionalString は、渡されなければ value を nil のままにする引数を足します。- で始まる値は受け付けません。値を忘れると、
// 書き込みを抑える --json などが値として消えるためです。
func optionalString(flags *flag.FlagSet, name string, value **string) {
	flags.Func(name, "", func(v string) error {
		if strings.HasPrefix(v, "-") {
			return errMissingValue
		}

		*value = &v

		return nil
	})
}

// parseFlags は、引数を読みます。知らない引数と余分な引数は errUsage です。
func parseFlags(flags *flag.FlagSet, args []string) error {
	flags.SetOutput(io.Discard)

	if err := flags.Parse(args); err != nil {
		return xerrors.Wrap(errUsage, err.Error())
	}

	if flags.NArg() > 0 {
		return xerrors.Wrap(errUsage, flags.Arg(0))
	}

	return nil
}

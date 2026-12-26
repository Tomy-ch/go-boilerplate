// closed-loop は、打刻された開発の窓とセッションの記録を Feedback Issue として起票し、窓と Issue を報告し、Issue を統合します。
//
//	closed-loop report [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--transcripts <dir>] [--codex <dir>] [--json]
//	    打刻されたすべての窓のフェーズ区間と異常を、セッションの集計と併せて標準出力に出す。セッションの記録は、
//	    --transcripts（Claude）か --codex（Codex）で置き場を渡したときだけ読む。--from と --to はセッションにだけ効き、
//	    窓は絞らない。期間は JST の日で両端を含み、--to の既定は今日、--from の既定は --to の 7 日前。
//
//	closed-loop send [--transcripts <dir>] [--no-summary] [--dry-run]
//	    閉じていてまだ送っていない窓を、Feedback Issue として起票する。--transcripts（Claude）で置き場を渡せば活動も数え、
//	    claude に要約させる。--no-summary は計測値だけを送る。--dry-run は送る内容を出し、GitHub にも状態にも書かない。
//	    別の送出が動いていれば、何もせずに 0 で終える。送れなかった窓は保留にし、理由を標準エラーに出して 0 で終える。
//	closed-loop send --retry-unconfirmed <window> [--transcripts <dir>] [--no-summary]
//	    作成の結果が分からない窓だけを、既存の Issue と照合し、無ければ送り直す。
//	closed-loop send --preview-summary <window> <session>
//	    閉じた窓を claude に要約させて出す。送らない。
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
	"path/filepath"
	"strings"
	"time"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/origin"
	"go-boilerplate/scripts/lib/reporoot"
)

const (
	exitFailure = 1
	exitUsage   = 2
)

var (
	errUsage        = xerrors.New("使い方が誤っています（closed-loop report|send|weekly [flags]）")
	errMissingValue = xerrors.New("値がありません（- で始まる値は指定できません）")
)

// environment は、実行ごとに変わる外側の値です。
type environment struct {
	root   string
	now    time.Time
	runner exec.Runner
	// launch は、標準エラーを捨てる Runner を作ります。
	launch launcher
	feed   feeder
	errOut io.Writer
	home   string
	// environ は、起動元の環境変数です。
	environ []string
	// codexHome は、Codex の設定の置き場です。
	codexHome string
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

	home, codexHome, err := homes(os.UserHomeDir, os.Getenv("CODEX_HOME"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "closed-loop: %v\n", err)
		os.Exit(exitFailure)
	}

	env := environment{
		root: root, now: time.Now(), runner: exec.OS{}, launch: launch, feed: feed, errOut: os.Stderr,
		home: home, environ: os.Environ(), codexHome: codexHome,
	}

	if err := run(context.Background(), os.Args[1:], env, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "closed-loop: %v\n", err)

		if xerrors.Is(err, errUsage) {
			os.Exit(exitUsage)
		}

		os.Exit(exitFailure)
	}
}

// homes は、利用者のホームと Codex の設定の置き場を返します。codexHome が空なら、既定の置き場です。
func homes(userHome func() (string, error), codexHome string) (string, string, error) {
	home, err := userHome()
	if err != nil {
		return "", "", err
	}

	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}

	codexHome, err = filepath.Abs(codexHome)

	return home, codexHome, err
}

// git は、リポジトリの直下で git を実行し、標準出力を返す関数を作ります。別のリポジトリや設定を指す GIT_ の環境変数は
// 渡しません。
func (e environment) git(ctx context.Context) origin.Command {
	return e.command(ctx, e.launch(withoutGit(e.environ), nil), "git")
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
	case "send":
		opts, err := parseSendOptions(args[1:])
		if err != nil {
			return err
		}

		return runSend(ctx, opts, env, out)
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

// optionalString は、渡されなければ value を nil のままにする引数を足します。- で始まる値は受け付けません。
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

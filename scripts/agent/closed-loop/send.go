package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/origin"
	"go-boilerplate/scripts/agent/closed-loop/reading"
	"go-boilerplate/scripts/agent/closed-loop/send"
	"go-boilerplate/scripts/agent/closed-loop/transcript"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

const (
	summaryTimeout = 3 * time.Minute
	previewFlag    = "--preview-summary"
	previewArgs    = 3
	// stopped と notSummarized は、失敗の理由の前に置き、確かめる所を示します。
	stopped = "送出を中断しました。ローカル索引・試行記録の形式と権限、GitHub の接続・一覧を確認してください"

	notSummarized = "要約を作成できませんでした。窓・セッションの所属、候補、モデルの設定を確認してください"
)

// sendOptions は、send の引数です。
type sendOptions struct {
	// transcripts は、Claude の記録の置き場です。空なら読みません。
	transcripts       string
	dryRun, noSummary bool
	// retry は、送り直す窓です。
	retry string
	// previewWindow と previewSession は、要約だけを見る窓とセッションです。どちらもあるか、どちらも空です。
	previewWindow, previewSession string
}

func parseSendOptions(args []string) (sendOptions, error) {
	if len(args) > 0 && args[0] == previewFlag {
		if len(args) != previewArgs || !send.IsWindowID(args[1]) || !send.IsWindowID(args[2]) {
			return sendOptions{}, xerrors.Wrap(errUsage, previewFlag)
		}

		return sendOptions{previewWindow: args[1], previewSession: args[2]}, nil
	}

	var (
		opts               sendOptions
		transcripts, retry *string
	)

	flags := flag.NewFlagSet("send", flag.ContinueOnError)
	optionalString(flags, "transcripts", &transcripts)
	optionalString(flags, "retry-unconfirmed", &retry)
	flags.BoolVar(&opts.dryRun, "dry-run", false, "")
	flags.BoolVar(&opts.noSummary, "no-summary", false, "")

	if err := parseFlags(flags, args); err != nil {
		return sendOptions{}, err
	}

	if transcripts != nil {
		if *transcripts == "" {
			return sendOptions{}, xerrors.Wrap(errUsage, "--transcripts")
		}

		opts.transcripts = *transcripts
	}

	if retry != nil {
		if !send.IsWindowID(*retry) || opts.dryRun {
			return sendOptions{}, xerrors.Wrap(errUsage, "--retry-unconfirmed")
		}

		opts.retry = *retry
	}

	return opts, nil
}

// runSend は、閉じた窓を送るか、送る内容を出すか、要約だけを見せます。別の送出が動いていれば、何もせずに成功します。
func runSend(ctx context.Context, opts sendOptions, env environment, out io.Writer) error {
	// 子プロセスには端末の中断が届かないので、信号を受けて止める。2 度目の信号では、記録を読んでいる途中でも終わる。
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer context.AfterFunc(ctx, stop)()

	if opts.previewWindow != "" {
		return preview(ctx, opts, env, out)
	}

	if err := deliver(ctx, opts, env, out); err != nil {
		return xerrors.Wrap(err, stopped)
	}

	return nil
}

func deliver(ctx context.Context, opts sendOptions, env environment, out io.Writer) error {
	git := env.command(ctx, env.launch(nil, nil), "git")

	commonDir, err := window.GitCommonDir(git)
	if err != nil {
		return err
	}

	sender := send.Sender{
		Records: window.RecordsIn(commonDir),
		Observer: send.Observer{
			Activity: env.source(ctx, commonDir, opts.transcripts).Read,
			Skills:   send.DeclaredSkills(git),
		},
		Git: git, GitHub: env.command(ctx, env.launch(nil, nil), "gh"),
		Now: env.now, Out: out, ErrOut: env.errOut,
	}

	if opts.dryRun {
		return sender.DryRun()
	}

	lock, err := send.Lock(sender.Records)
	if xerrors.Is(err, send.ErrBusy) {
		_, err = fmt.Fprintf(env.errOut, "%v。\n", send.ErrBusy)

		return err
	}

	if err != nil {
		return err
	}

	defer func() { _ = lock.Close() }()

	sender.Create = env.command(ctx, env.launch(nil, lock), "gh")
	if !opts.noSummary {
		sender.Model = env.model(ctx)
	}

	if opts.retry != "" {
		return sender.Retry(ctx, opts.retry)
	}

	return sender.Send(ctx)
}

func preview(ctx context.Context, opts sendOptions, env environment, out io.Writer) error {
	commonDir, err := window.GitCommonDir(env.command(ctx, env.launch(nil, nil), "git"))
	if err != nil {
		return xerrors.Wrap(err, notSummarized)
	}

	windows, err := window.Collect(os.DirFS(window.RecordsIn(commonDir).Marks))
	if err != nil {
		return xerrors.Wrap(err, notSummarized)
	}

	source := env.source(ctx, commonDir, filepath.Join(env.home, ".claude", "projects"))

	summary, err := send.Preview(windows, opts.previewWindow, opts.previewSession, send.Observer{Activity: source.Read}, env.model(ctx))
	if err != nil {
		return err
	}

	_, err = io.WriteString(out, summaryText(*summary))

	return err
}

func summaryText(summary reading.Summary) string {
	var text strings.Builder

	for _, name := range issue.SectionNames {
		if section, found := summary.Sections[name]; found {
			fmt.Fprintf(&text, "## %s\n\n%s\n\n", name, section)
		}
	}

	if len(summary.Kinds) > 0 {
		names := make([]string, 0, len(summary.Kinds))
		for _, kind := range summary.Kinds {
			names = append(names, string(kind))
		}

		fmt.Fprintf(&text, "分類候補 %s\n", strings.Join(names, ", "))
	}

	return text.String()
}

// command は、リポジトリの直下で name を実行し、標準出力を返す関数を作ります。
func (e environment) command(ctx context.Context, runner exec.Runner, name string) origin.Command {
	return func(args ...string) (string, error) {
		out, err := runner.Output(ctx, e.root, nil, name, args)

		return string(out), err
	}
}

func (e environment) source(ctx context.Context, commonDir, claudeProjects string) transcript.Source {
	return transcript.Source{
		ClaudeProjects: claudeProjects,
		CodexHome:      e.codexHome,
		CommonDir:      commonDir,
		Git:            transcript.Git(e.command(ctx, e.launch(withoutGit(os.Environ()), nil), "git")),
	}
}

// model は、道具も設定も読ませずに claude へ問う関数を作ります。
func (e environment) model(ctx context.Context) send.Model {
	return func(prompt string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, summaryTimeout)
		defer cancel()

		return e.feed(ctx, os.TempDir(), prompt, "claude",
			"-p", "--model", "sonnet", "--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence")
	}
}

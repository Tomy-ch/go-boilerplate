package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/weekly"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

var errBlocked = xerrors.New("統合を最後まで進められませんでした")

// weeklyOptions は、weekly の引数です。渡されなかった日付は nil です。
type weeklyOptions struct {
	from, to                               *string
	json, consolidate, consolidationStatus bool
	draftPrompt                            bool
	publishDrafts                          *string
}

func parseWeeklyOptions(args []string) (weeklyOptions, error) {
	var opts weeklyOptions

	flags := flag.NewFlagSet("weekly", flag.ContinueOnError)
	optionalString(flags, "from", &opts.from)
	optionalString(flags, "to", &opts.to)
	flags.BoolVar(&opts.json, "json", false, "")
	flags.BoolVar(&opts.consolidate, "consolidate", false, "")
	flags.BoolVar(&opts.consolidationStatus, "consolidation-status", false, "")
	flags.BoolVar(&opts.draftPrompt, "draft-prompt", false, "")
	optionalString(flags, "publish-drafts", &opts.publishDrafts)

	if err := parseFlags(flags, args); err != nil {
		return opts, err
	}

	if (opts.draftPrompt || opts.publishDrafts != nil) &&
		(opts.json || opts.consolidate || opts.consolidationStatus || opts.from != nil || opts.to != nil ||
			(opts.draftPrompt && opts.publishDrafts != nil)) {
		return opts, errUsage
	}

	return opts, nil
}

func runWeekly(ctx context.Context, opts weeklyOptions, env environment, out io.Writer) error {
	github, err := weekly.Connect(ctx, env.git(ctx), env.runner, env.root)
	if err != nil {
		return err
	}

	if opts.draftPrompt {
		prompt, err := github.DraftPrompt(ctx)
		if err != nil {
			return err
		}

		_, err = io.WriteString(out, prompt)

		return err
	}

	if opts.publishDrafts != nil {
		answer, err := os.ReadFile(*opts.publishDrafts)
		if err != nil {
			return err
		}

		numbers, err := github.PublishDrafts(ctx, string(answer))
		_, writeErr := fmt.Fprintf(out, "統合案: %s\n", weekly.References(numbers))

		return xerrors.Join(err, writeErr)
	}

	if !opts.consolidationStatus && (!opts.consolidate || opts.json) {
		return summarize(ctx, opts, env, github, out)
	}

	commonDir, err := window.GitCommonDir(env.git(ctx))
	if err != nil {
		return err
	}

	consolidator := weekly.NewConsolidator(window.RecordsIn(commonDir).Dir, github)
	if opts.consolidationStatus {
		status, err := consolidator.Status()
		if err != nil {
			return err
		}

		return writeLines(out, status)
	}

	// claude には端末の中断が届かず、ロックも残るので、信号を受けて自分で片付ける。
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)

	// 出力の読み手が止まると中断も効かなくなるので、ロックを外して信号の扱いを戻すまで out に書かない。
	var notice bytes.Buffer

	outcome, err := consolidator.Run(ctx, func() ([]weekly.Concern, error) { return askConcerns(ctx, env, github, &notice) })

	interrupted := ctx.Err()

	stop()

	if interrupted != nil {
		return cmp.Or(err, interrupted)
	}

	_, writeErr := notice.WriteTo(out)
	if err := xerrors.Join(err, writeErr); err != nil {
		return err
	}

	if err := writeLines(out, append([]string{""}, outcome.Status...)); err != nil {
		return err
	}

	if len(outcome.Blocked) > 0 {
		return xerrors.Join(writeLines(env.errOut, outcome.Blocked), errBlocked)
	}

	return nil
}

func summarize(ctx context.Context, opts weeklyOptions, env environment, github weekly.GitHub, out io.Writer) error {
	period, err := report.ResolveWeekly(opts.from, opts.to, env.now)
	if err != nil {
		return err
	}

	issues, err := github.Feedback(ctx)
	if err != nil {
		return err
	}

	integrations, err := github.Integrations(ctx)
	if err != nil {
		return err
	}

	summary, err := weekly.Summarize(period, issues, integrations, func() (map[int]weekly.PullRequest, error) {
		return github.PullRequests(ctx)
	})
	if err != nil {
		return err
	}

	workers, err := github.WorkerObservations(ctx)
	if err != nil {
		return xerrors.Wrap(err, "worker 観測を読めません")
	}
	if workers != nil {
		summary.CountWorkers(workers)
	}

	if summary.PullRequestsUnreadable {
		_, _ = fmt.Fprintf(env.errOut, "closed-loop: PR の時刻を読めません: %v\n", summary.PullRequestsError)
	}

	if opts.json {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")

		return enc.Encode(summary)
	}

	_, err = io.WriteString(out, weeklyText(summary))

	return err
}

// askConcerns は、開いていて改善案と分類のある Feedback Issue を、claude に関心ごとへ分けさせます。分類が無くて残す
// 番号は out に書きます。材料が無ければ、claude を呼ばずに 0 件を返します。
func askConcerns(ctx context.Context, env environment, github weekly.GitHub, out io.Writer) ([]weekly.Concern, error) {
	issues, err := github.Feedback(ctx)
	if err != nil {
		return nil, err
	}

	targets, unclassified := weekly.Sources(issues)

	if len(unclassified) > 0 {
		numbers := make([]int, 0, len(unclassified))
		for _, source := range unclassified {
			numbers = append(numbers, source.Number)
		}

		if _, err := fmt.Fprintf(out, "統合: 分類が無いので開いたまま残す %d 件 %s\n", len(numbers), weekly.References(numbers)); err != nil {
			return nil, err
		}
	}

	if len(targets) == 0 {
		return nil, nil
	}

	integrations, err := github.Integrations(ctx)
	if err != nil {
		return nil, err
	}

	targets = weekly.UncoveredSources(targets, integrations)
	if len(targets) == 0 {
		return nil, nil
	}

	answer, err := env.model(ctx)(weekly.Prompt(targets))
	if err != nil {
		return nil, err
	}

	return weekly.ParseConcerns(answer, targets)
}

func writeLines(out io.Writer, lines []string) error {
	_, err := io.WriteString(out, strings.Join(lines, "\n")+"\n")

	return err
}

package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const pollLimit = 24

var (
	errNothing  = xerrors.New("❌ 対象の実行がありません")
	errRefused  = xerrors.New("❌ GitHub が受け付けませんでした")
	errTimedOut = xerrors.New("❌ 時間内に状態が変わりませんでした")
)

type controller struct {
	github github
}

func (c controller) hold(ctx context.Context, number int, out io.Writer) error {
	pr, err := c.github.operable(ctx, number)
	if err != nil {
		return err
	}
	runs, err := c.github.runs(ctx, pr)
	if err != nil {
		return err
	}
	targets := unfinished(runs)
	if len(targets) == 0 {
		return xerrors.Wrap(errNothing, "終わっていない実行")
	}

	// CI Gate が動いたまま検査を止めると、取り消しを失敗と数えて赤を付ける。
	if _, err := c.stop(ctx, pr, unfinishedGates); err != nil {
		return err
	}
	if err := c.github.unchanged(ctx, pr); err != nil {
		return err
	}
	runs, err = c.stop(ctx, pr, unfinished)
	if err != nil {
		return err
	}
	if err := c.github.unchanged(ctx, pr); err != nil {
		return err
	}

	stopped := 0
	for _, run := range runs {
		if run.Conclusion == conclusionCancelled && slices.ContainsFunc(targets, run.same) {
			stopped++
		}
	}
	_, err = fmt.Fprintf(out, "#%d の実行を %d 本止めました（先頭 %s）\n", pr.Number, stopped, pr.Head)

	return err
}

func (c controller) resume(ctx context.Context, number int, out io.Writer) error {
	pr, err := c.github.operable(ctx, number)
	if err != nil {
		return err
	}
	runs, err := c.github.runs(ctx, pr)
	if err != nil {
		return err
	}
	checks, gates := resumable(latestRuns(runs))
	if len(checks)+len(gates) == 0 {
		return xerrors.Wrap(errNothing, "取り消された実行")
	}

	// 前の回の取り消しが一覧に残るうちに CI Gate を起こすと、失敗と数えて赤を付ける。
	for _, targets := range [][]workflowRun{checks, gates} {
		if err := c.start(ctx, pr, targets); err != nil {
			return err
		}
		if err := c.github.unchanged(ctx, pr); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "#%d の実行を %d 本起こしました（先頭 %s）\n", pr.Number, len(checks)+len(gates), pr.Head)

	return err
}

func (c controller) stop(ctx context.Context, pr pullRequest, pending func([]workflowRun) []workflowRun) ([]workflowRun, error) {
	runs, err := c.github.runs(ctx, pr)
	if err != nil {
		return nil, err
	}

	return c.settle(ctx, pr, c.github.post(ctx, pending(runs), "cancel"), pending)
}

func (c controller) start(ctx context.Context, pr pullRequest, targets []workflowRun) error {
	if len(targets) == 0 {
		return nil
	}
	_, err := c.settle(ctx, pr, c.github.post(ctx, targets, "rerun"), func(runs []workflowRun) []workflowRun {
		return slices.DeleteFunc(slices.Clone(targets), func(target workflowRun) bool {
			return slices.ContainsFunc(runs, func(run workflowRun) bool { return run.same(target) && run.Attempt > target.Attempt })
		})
	})

	return err
}

func (c controller) settle(
	ctx context.Context, pr pullRequest, refused map[int64]bool, pending func([]workflowRun) []workflowRun,
) ([]workflowRun, error) {
	for poll := 1; ; poll++ {
		runs, err := c.github.runs(ctx, pr)
		if err != nil {
			return nil, err
		}
		left := pending(runs)
		if len(left) == 0 {
			return runs, nil
		}
		if poll == pollLimit {
			return nil, xerrors.Wrap(errTimedOut, names(left))
		}
		// 受け付けられた分が落ち着くまで待ってから、受け付けられなかったものだけを知らせる。
		if !slices.ContainsFunc(left, func(run workflowRun) bool { return !refused[run.ID] }) {
			return nil, xerrors.Wrap(errRefused, names(left))
		}
		if err := c.github.sleep(ctx, pollInterval); err != nil {
			return nil, err
		}
	}
}

func resumable(latest []workflowRun) ([]workflowRun, []workflowRun) {
	var checks, gates []workflowRun
	for _, run := range latest {
		switch {
		case !run.finished():
		case !run.isGate() && run.Conclusion == conclusionCancelled:
			checks = append(checks, run)
		case run.isGate() && run.Conclusion != conclusionSuccess:
			gates = append(gates, run)
		}
	}
	// 止めている間に起きた CI Gate は、取り消しを数えて赤で終わる。検査を起こすなら、それも起こす。
	if len(checks) == 0 {
		gates = slices.DeleteFunc(gates, func(run workflowRun) bool { return run.Conclusion != conclusionCancelled })
	}

	return checks, gates
}

func unfinished(runs []workflowRun) []workflowRun {
	return slices.DeleteFunc(slices.Clone(runs), workflowRun.finished)
}

func unfinishedGates(runs []workflowRun) []workflowRun {
	return slices.DeleteFunc(unfinished(runs), func(run workflowRun) bool { return !run.isGate() })
}

func (r workflowRun) same(other workflowRun) bool {
	return r.ID == other.ID
}

func names(runs []workflowRun) string {
	list := make([]string, 0, len(runs))
	for _, run := range runs {
		list = append(list, run.name())
	}
	slices.Sort(list)

	return strings.Join(list, ", ")
}

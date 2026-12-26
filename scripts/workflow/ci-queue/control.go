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
	errGate     = xerrors.New("❌ CI Gate を起こせませんでした。GitHub の画面で CI Gate だけを再実行してください")
	errLeft     = xerrors.New("❌ 取り消された検査が残っているので、CI Gate を起こしていません。もう一度実行してください")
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

	// 止まりきっていない CI Gate は、検査の取り消しを失敗と数える。途中で始まった CI Gate は、判定まで
	// 2 分待つ（scripts/pr-checks/gate.go の earliestVerdict）ので、検査の後で止めれば間に合う。
	for _, pending := range []func([]workflowRun) []workflowRun{unfinishedGates, unfinishedChecks, unfinishedGates} {
		if runs, err = c.stop(ctx, pr, pending); err != nil {
			return err
		}
		if err := c.github.unchanged(ctx, pr); err != nil {
			return err
		}
	}

	stopped, err := countStopped(targets, runs)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "#%d の実行を %d 本止めました。%d 本は、止まる前に終わりました（先頭 %s）\n",
		pr.Number, stopped, len(targets)-stopped, pr.Head)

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
	// 止めている間に起きた CI Gate は、取り消しを数えて赤で終わる。起こす検査が無ければ、赤は検査の失敗による。
	if len(checks) == 0 {
		gates = slices.DeleteFunc(gates, func(run workflowRun) bool { return run.Conclusion != conclusionCancelled })
	}
	if len(checks)+len(gates) == 0 {
		return xerrors.Wrap(errNothing, "取り消された実行")
	}

	if len(checks) > 0 {
		// 受け付けの直後は前の回の取り消しが一覧に残り、CI Gate がそれを失敗と数える。
		if runs, err = c.start(ctx, pr, checks); err != nil {
			return err
		}
		if err := c.github.unchanged(ctx, pr); err != nil {
			return err
		}
		var left []workflowRun
		if left, gates = resumable(latestRuns(runs)); len(left) > 0 {
			return xerrors.Wrap(errLeft, names(left))
		}
	}
	if len(gates) > 0 {
		if _, err := c.start(ctx, pr, gates); err != nil {
			return xerrors.Join(errGate, err)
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

func (c controller) start(ctx context.Context, pr pullRequest, targets []workflowRun) ([]workflowRun, error) {
	return c.settle(ctx, pr, c.github.post(ctx, targets, "rerun"), func(runs []workflowRun) []workflowRun {
		return slices.DeleteFunc(slices.Clone(targets), func(target workflowRun) bool {
			return slices.ContainsFunc(runs, func(run workflowRun) bool { return run.same(target) && run.Attempt > target.Attempt })
		})
	})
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
		case run.isGate() && run.Conclusion != conclusionSuccess:
			gates = append(gates, run)
		case !run.isGate() && run.Conclusion == conclusionCancelled:
			checks = append(checks, run)
		}
	}

	return checks, gates
}

func countStopped(targets, runs []workflowRun) (int, error) {
	stopped := 0
	for _, target := range targets {
		i := slices.IndexFunc(runs, target.same)
		if i < 0 {
			return 0, xerrors.Wrap(errRunList, target.name()+" が一覧から消えました")
		}
		if runs[i].Conclusion == conclusionCancelled {
			stopped++
		}
	}

	return stopped, nil
}

func unfinished(runs []workflowRun) []workflowRun {
	return slices.DeleteFunc(slices.Clone(runs), workflowRun.finished)
}

func unfinishedGates(runs []workflowRun) []workflowRun {
	return slices.DeleteFunc(unfinished(runs), func(run workflowRun) bool { return !run.isGate() })
}

func unfinishedChecks(runs []workflowRun) []workflowRun {
	return slices.DeleteFunc(unfinished(runs), workflowRun.isGate)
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

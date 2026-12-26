package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const pollLimit = 36

var (
	errNothing  = xerrors.New("❌ 対象の実行がありません")
	errRefused  = xerrors.New("❌ GitHub が受け付けませんでした")
	errGate     = xerrors.New("❌ CI Gate が起きたことを確かめられませんでした。GitHub の画面で見て、動いていなければ CI Gate だけを再実行してください")
	errShared   = xerrors.New("❌ 同じ CI Gate がほかの pull request の分も兼ねているので、操作しません")
	errLeft     = xerrors.New("❌ 取り消された検査が残っているので、CI Gate を起こしていません。もう一度実行してください")
	errTimedOut = xerrors.New("❌ 時間内に状態が変わりませんでした")
)

type controller struct {
	github github
}

// runs は、pull request の実行を返す。CI Gate がほかの pull request の分も兼ねていれば、操作できないので失敗する。
func (c controller) runs(ctx context.Context, pr pullRequest) ([]workflowRun, error) {
	runs, err := c.github.runs(ctx, pr)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(runs, func(run workflowRun) bool { return run.isGate() && len(run.PullRequests) > 1 }) {
		return nil, errShared
	}

	return runs, nil
}

func (c controller) hold(ctx context.Context, number int, out io.Writer) error {
	pr, err := c.github.operable(ctx, number)
	if err != nil {
		return err
	}
	runs, err := c.runs(ctx, pr)
	if err != nil {
		return err
	}
	targets := unfinished(runs)
	if len(targets) == 0 {
		return xerrors.Wrap(errNothing, "終わっていない実行")
	}
	runs, refused, err := c.stop(ctx, pr, runs)
	if err != nil {
		return err
	}
	stopped, err := countStopped(targets, runs)
	if err != nil {
		return err
	}

	text := fmt.Sprintf("#%d の実行を %d 本止めました。%d 本は、止まる前に終わりました（先頭 %s）\n", pr.Number, stopped, len(targets)-stopped, pr.Head)
	if len(refused) > 0 {
		text += "取り消しを断られ、自分で終わった実行: " + names(refused) + "\n"
	}
	_, err = io.WriteString(out, text)

	return err
}

func (c controller) resume(ctx context.Context, number int, out io.Writer) error {
	pr, err := c.github.operable(ctx, number)
	if err != nil {
		return err
	}
	runs, err := c.runs(ctx, pr)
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
		if err := c.start(ctx, pr, checks); err != nil {
			return err
		}
		if err := c.github.unchanged(ctx, pr); err != nil {
			return err
		}
		if runs, err = c.runs(ctx, pr); err != nil {
			return err
		}
		var left []workflowRun
		if left, gates = resumable(latestRuns(runs)); len(left) > 0 {
			return xerrors.Wrap(errLeft, names(left))
		}
	}
	if len(gates) > 0 {
		if err := c.start(ctx, pr, gates); err != nil {
			return xerrors.Join(errGate, err)
		}
		if err := c.github.unchanged(ctx, pr); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "#%d の実行を %d 本起こしました（先頭 %s）\n", pr.Number, len(checks)+len(gates), pr.Head)

	return err
}

// stop は、終わっていない実行が無くなるまで取り消し、最後の一覧と、取り消しを断られた実行を返す。
func (c controller) stop(ctx context.Context, pr pullRequest, runs []workflowRun) ([]workflowRun, []workflowRun, error) {
	var asked, refused []workflowRun
	for poll := 1; ; poll++ {
		if err := c.github.unchanged(ctx, pr); err != nil {
			return nil, nil, err
		}
		left := nextToStop(runs)
		if len(left) == 0 {
			return runs, refused, nil
		}
		if poll == pollLimit {
			return nil, nil, xerrors.Wrap(errTimedOut, names(left))
		}
		fresh := without(left, asked)
		failed := c.github.post(ctx, fresh, "cancel")
		asked = append(asked, fresh...)
		refused = append(refused, slices.DeleteFunc(fresh, func(run workflowRun) bool { return !failed[run.ID] })...)

		if err := c.github.sleep(ctx, pollInterval); err != nil {
			return nil, nil, err
		}
		var err error
		if runs, err = c.runs(ctx, pr); err != nil {
			return nil, nil, err
		}
		if still := nextToStop(runs); len(still) > 0 && len(without(still, refused)) == 0 {
			return nil, nil, xerrors.Wrap(errRefused, names(still))
		}
	}
}

// start は、targets を再実行し、新しい回が一覧に見えるまで待つ。
func (c controller) start(ctx context.Context, pr pullRequest, targets []workflowRun) error {
	refused := c.github.post(ctx, targets, "rerun")
	for poll := 1; ; poll++ {
		runs, err := c.runs(ctx, pr)
		if err != nil {
			return err
		}
		left := slices.DeleteFunc(slices.Clone(targets), func(target workflowRun) bool {
			return slices.ContainsFunc(runs, func(run workflowRun) bool { return run.same(target) && run.Attempt > target.Attempt })
		})
		switch {
		case len(left) == 0:
			return nil
		case !slices.ContainsFunc(left, func(run workflowRun) bool { return !refused[run.ID] }):
			return xerrors.Wrap(errRefused, names(left))
		case poll == pollLimit:
			return xerrors.Wrap(errTimedOut, names(left))
		}
		if err := c.github.sleep(ctx, pollInterval); err != nil {
			return err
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

// nextToStop は、次に止める実行を返す。CI Gate は検査の取り消しを失敗と数えるので、動いているうちは CI Gate だけを返す。
func nextToStop(runs []workflowRun) []workflowRun {
	left := unfinished(runs)
	if gates := slices.DeleteFunc(slices.Clone(left), func(run workflowRun) bool { return !run.isGate() }); len(gates) > 0 {
		return gates
	}

	return left
}

func without(runs, excluded []workflowRun) []workflowRun {
	return slices.DeleteFunc(slices.Clone(runs), func(run workflowRun) bool { return slices.ContainsFunc(excluded, run.same) })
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

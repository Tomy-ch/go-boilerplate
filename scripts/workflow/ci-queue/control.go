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
	errGate     = xerrors.New("❌ CI Gate が起きたことを確かめられませんでした。GitHub の画面で見て、まだこの回のままなら、CI Gate だけを再実行してください")
	errShared   = xerrors.New("❌ 同じ CI Gate がほかの pull request の分も兼ねているので、操作しません")
	errLeft     = xerrors.New("❌ 取り消された検査が残っているので、CI Gate を起こしていません。もう一度実行してください")
	errTimedOut = xerrors.New("❌ 時間内に状態が変わりませんでした")
	errStopping = xerrors.New("❌ 取り消しの途中の実行が在るので、何も起こしていません。終わってから、もう一度実行してください")
)

type controller struct {
	github github
}

// stopped は、最後の一覧と、途中で動いていた実行、取り消しを送った実行、そのうち断られた実行、
// 取り消しは効いたが終わりきっていない実行。
type stopped struct {
	runs      []workflowRun
	running   []workflowRun
	asked     []workflowRun
	refused   []workflowRun
	lingering []workflowRun
}

// restart は、起こす検査と CI Gate。
type restart struct {
	checks []workflowRun
	gates  []workflowRun
}

// runs は、pull request の実行を返す。seen は前に読んだ一覧で、そこに在った実行が無ければ、終わったかを
// 確かめられないので失敗する。CI Gate がほかの pull request の分も兼ねていれば、操作できないので失敗する。
func (c controller) runs(ctx context.Context, pr pullRequest, seen []workflowRun) ([]workflowRun, error) {
	runs, err := c.github.runs(ctx, pr)
	if err != nil {
		return nil, err
	}
	for _, run := range seen {
		if !slices.ContainsFunc(runs, run.same) {
			return nil, xerrors.Wrap(errRunList, run.name()+" が一覧から消えました")
		}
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
	runs, err := c.runs(ctx, pr, nil)
	if err != nil {
		return err
	}
	if len(unfinished(runs)) == 0 {
		return xerrors.Wrap(errNothing, "終わっていない実行")
	}
	done, err := c.stop(ctx, pr, runs)
	if err != nil {
		return err
	}
	ended := without(done.ended(), done.lingering)
	canceled := slices.DeleteFunc(slices.Clone(ended), func(run workflowRun) bool { return run.Conclusion != conclusionCancelled })

	text := fmt.Sprintf("#%d の動いていた実行 %d 本のうち、%d 本が取り消しで止まり、%d 本は先に終わりました（先頭 %s）\n",
		pr.Number, len(ended)+len(done.lingering), len(canceled), len(ended)-len(canceled), pr.Head)
	if len(done.lingering) > 0 {
		text += "取り消しは効いたが、後片付けが残る実行（起こすのは終わってから）: " + names(done.lingering) + "\n"
	}
	if len(done.refused) > 0 {
		text += "取り消しを断られたが、もう動いていない実行: " + names(done.refused) + "\n"
	}
	_, err = io.WriteString(out, text)

	return err
}

func (c controller) resume(ctx context.Context, number int, out io.Writer) error {
	pr, err := c.github.operable(ctx, number)
	if err != nil {
		return err
	}
	runs, err := c.runs(ctx, pr, nil)
	if err != nil {
		return err
	}
	latest := latestRuns(runs)
	stopping, err := c.github.interrupted(ctx, unfinished(latest))
	if err != nil {
		return err
	}
	if len(stopping) > 0 {
		return xerrors.Wrap(errStopping, names(stopping))
	}
	targets := resumable(latest, false)
	if len(targets.checks) > 0 {
		if err := c.start(ctx, pr, runs, targets.checks); err != nil {
			return err
		}
	}
	if err := c.github.unchanged(ctx, pr); err != nil {
		return err
	}
	if runs, err = c.runs(ctx, pr, runs); err != nil {
		return err
	}
	// 取り消された検査が残るうちに CI Gate を起こすと、それを失敗と数える。
	next := resumable(latestRuns(runs), len(targets.checks) > 0)
	if len(next.checks) > 0 {
		return xerrors.Wrap(errLeft, names(next.checks))
	}
	if len(targets.checks)+len(next.gates) == 0 {
		return xerrors.Wrap(errNothing, "取り消された実行")
	}
	if len(next.gates) > 0 {
		if err := c.start(ctx, pr, runs, next.gates); err != nil {
			return xerrors.Wrap(xerrors.Join(errGate, err), attempts(next.gates))
		}
		if err := c.github.unchanged(ctx, pr); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "#%d の実行を %d 本起こしました（先頭 %s）\n", pr.Number, len(targets.checks)+len(next.gates), pr.Head)

	return err
}

// stop は、終わっていない実行が無くなるまで取り消す。時間が尽きても、残りのすべてに取り消しが効いていれば成功とする。
func (c controller) stop(ctx context.Context, pr pullRequest, runs []workflowRun) (stopped, error) {
	done := stopped{runs: runs}
	for poll := 1; ; poll++ {
		if err := c.github.unchanged(ctx, pr); err != nil {
			return stopped{}, err
		}
		done.running = append(done.running, unfinished(done.runs)...)
		left := nextToStop(done.runs)
		if len(left) == 0 {
			return done, nil
		}
		if poll == pollLimit {
			if err := c.linger(ctx, left, done); err != nil {
				return stopped{}, err
			}
			done.lingering = left

			return done, nil
		}
		fresh := without(left, done.asked)
		failed := c.github.post(ctx, fresh, "cancel")
		done.asked = append(done.asked, fresh...)
		done.refused = append(done.refused, slices.DeleteFunc(fresh, func(run workflowRun) bool { return !failed[run.ID] })...)

		if err := c.github.sleep(ctx, pollInterval); err != nil {
			return stopped{}, err
		}
		var err error
		if done.runs, err = c.runs(ctx, pr, done.runs); err != nil {
			return stopped{}, err
		}
		if still := nextToStop(done.runs); len(still) > 0 && len(without(still, done.refused)) == 0 {
			return stopped{}, xerrors.Wrap(errRefused, names(still))
		}
	}
}

// linger は、left のどれかに取り消しが効いていなければ失敗する。CI Gate が残れば、検査をまだ止めていないので失敗する。
func (c controller) linger(ctx context.Context, left []workflowRun, done stopped) error {
	timedOut := xerrors.Wrap(errTimedOut, names(left))
	if slices.ContainsFunc(left, workflowRun.isGate) || len(without(left, done.asked)) > 0 || len(without(left, done.refused)) < len(left) {
		return timedOut
	}
	canceled, err := c.github.interrupted(ctx, left)
	if err != nil {
		return xerrors.Join(timedOut, err)
	}
	if rest := without(left, canceled); len(rest) > 0 {
		return xerrors.Wrap(errTimedOut, names(rest))
	}

	return nil
}

// start は、targets を再実行し、新しい回が一覧に見えるまで待つ。
func (c controller) start(ctx context.Context, pr pullRequest, seen, targets []workflowRun) error {
	refused := c.github.post(ctx, targets, "rerun")
	for poll := 1; ; poll++ {
		runs, err := c.runs(ctx, pr, seen)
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

// resumable は、起こす検査と CI Gate を返す。
//
// 止めている間に起きた CI Gate は、取り消しを数えて赤で終わる。検査を起こさないときの赤は検査の失敗による
// ので、赤の CI Gate は、起こす検査が在るか、もう起こした（restarted）ときだけ返す。
func resumable(latest []workflowRun, restarted bool) restart {
	var next restart
	for _, run := range latest {
		switch {
		case !run.finished():
		case run.isGate() && run.Conclusion != conclusionSuccess:
			next.gates = append(next.gates, run)
		case !run.isGate() && run.Conclusion == conclusionCancelled:
			next.checks = append(next.checks, run)
		}
	}
	if len(next.checks) == 0 && !restarted {
		next.gates = slices.DeleteFunc(next.gates, func(run workflowRun) bool { return run.Conclusion != conclusionCancelled })
	}

	return next
}

// ended は、途中で動いていた実行を、実行ごとに 1 つずつ、最後の状態で返す。
func (s stopped) ended() []workflowRun {
	return slices.DeleteFunc(slices.Clone(s.runs), func(run workflowRun) bool { return !slices.ContainsFunc(s.running, run.same) })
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

// without は、runs から excluded と同じ回の実行を除く。
func without(runs, excluded []workflowRun) []workflowRun {
	return slices.DeleteFunc(slices.Clone(runs), func(run workflowRun) bool {
		return slices.ContainsFunc(excluded, func(other workflowRun) bool { return run.same(other) && run.Attempt == other.Attempt })
	})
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

func attempts(runs []workflowRun) string {
	list := make([]string, 0, len(runs))
	for _, run := range runs {
		list = append(list, fmt.Sprintf("run %d の %d 回目", run.ID, run.Attempt))
	}

	return strings.Join(list, ", ")
}

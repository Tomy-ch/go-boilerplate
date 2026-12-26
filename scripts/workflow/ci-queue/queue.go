package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	conclusionSuccess   = "success"
	conclusionCancelled = "cancelled" //nolint:misspell // GitHub API の値
	statusInProgress    = "in_progress"
	shortHead           = 9
	minSlots            = 3
	maxSlots            = 5
)

type counts struct {
	running   int
	waiting   int
	succeeded int
	failed    int
	stopped   int
}

type row struct {
	pr      pullRequest
	counts  counts
	started time.Time
}

type queue struct {
	rows    []row
	waiting int
}

func loadQueue(ctx context.Context, gh github) (queue, error) {
	prs, err := gh.pullRequests(ctx)
	if err != nil {
		return queue{}, err
	}

	loaded := queue{rows: make([]row, len(prs))}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(parallel)
	for i, pr := range prs {
		group.Go(func() error {
			runs, err := gh.runs(ctx, pr)
			loaded.rows[i] = newRow(pr, runs)

			return err
		})
	}
	group.Go(func() error {
		var err error
		loaded.waiting, err = gh.waiting(ctx)

		return err
	})
	if err := group.Wait(); err != nil {
		return queue{}, err
	}
	slices.SortFunc(loaded.rows, row.compare)

	return loaded, nil
}

func newRow(pr pullRequest, runs []workflowRun) row {
	r := row{pr: pr}
	for _, run := range runs {
		if r.started.IsZero() || run.CreatedAt.Before(r.started) {
			r.started = run.CreatedAt
		}
	}
	for _, run := range latestRuns(runs) {
		r.counts = r.counts.add(run)
	}

	return r
}

func (c counts) add(run workflowRun) counts {
	switch {
	case run.Status == statusInProgress:
		c.running++
	case !run.finished():
		c.waiting++
	case run.Conclusion == conclusionSuccess:
		c.succeeded++
	case run.Conclusion == conclusionCancelled:
		c.stopped++
	default:
		c.failed++
	}

	return c
}

func (c counts) active() bool {
	return c.running+c.waiting > 0
}

func (c counts) state() string {
	switch {
	case c.running > 0:
		return "走行"
	case c.waiting > 0:
		return "待ち"
	case c.failed > 0:
		return "赤"
	case c.stopped > 0:
		return "停止"
	case c.succeeded > 0:
		return "緑"
	default:
		return "無し"
	}
}

func (r row) compare(other row) int {
	if r.started.IsZero() != other.started.IsZero() {
		if r.started.IsZero() {
			return 1
		}

		return -1
	}

	return cmp.Or(r.started.Compare(other.started), cmp.Compare(r.pr.Number, other.pr.Number))
}

func (q queue) write(out io.Writer, workers int) error {
	var text strings.Builder
	text.WriteString("PR\t先頭\t状態\t走行\t待ち\t成功\t失敗\t停止\tmerge\t題\n")
	active := 0
	for _, r := range q.rows {
		if r.counts.active() {
			active++
		}
		c := r.counts
		fmt.Fprintf(&text, "#%d\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\n", r.pr.Number, r.pr.Head[:min(shortHead, len(r.pr.Head))],
			c.state(), c.running, c.waiting, c.succeeded, c.failed, c.stopped, r.pr.Merge, r.pr.Title)
	}
	fmt.Fprintf(&text, "走行か待ちの PR: %d 本 / リポジトリ全体の順番待ち: %d 件", active, q.waiting)
	if workers > 0 {
		fmt.Fprintf(&text, " / 枠: %d 本 / 空き: %d 本", slots(workers), slots(workers)-active)
	}
	text.WriteString("\n")

	_, err := io.WriteString(out, text.String())

	return err
}

func slots(workers int) int {
	return min(max(workers, minSlots), maxSlots)
}

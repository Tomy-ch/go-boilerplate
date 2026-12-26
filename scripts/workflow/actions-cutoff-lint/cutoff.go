package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const cutOffHeading = "CUT OFF"

var (
	// ジョブとステップのキーは同じ名前を持つので、桁で見分ける。
	jobUsesRe    = regexp.MustCompile(`^ {4}uses:[` + workflow.Space + `]*[^` + workflow.Space + `]`)
	jobTimeoutRe = regexp.MustCompile(`^ {4}timeout-minutes:[` + workflow.Space + `]*[^` + workflow.Space + `]`)
	stepIfRe     = regexp.MustCompile(`^(?: {6}- | {8})if:[ \t]*([^\r]*)$`)
	stepTitleRe  = regexp.MustCompile(`^ {10}title:[ \t]*([^\r]*)$`)
	continuedRe  = regexp.MustCompile(`^ {9,}[^` + workflow.Space + `]`)

	commentUsesRe = workflow.StepUsesPattern(workflow.CommentAction)
	// failure() は cancelled のとき false なので、到達する関数に数えない。
	reachesCancelledRe = regexp.MustCompile(
		`\b(?:always|cancelled)[` + workflow.Space + `]*\([` + workflow.Space + `]*\)`,
	)

	blockScalarHeads = []string{"", ">", ">-", "|", "|-"}
)

// scan は workflow 1 本以上を調べた結果。jobs と steps は、実際に検査した数。
type scan struct {
	findings []lintreport.Finding
	jobs     int
	steps    int
}

// located はステップから読んだ値と、それが書かれている行番号。
type located struct {
	line  int
	value string
}

// scanWorkflow は workflow 1 本を調べ、打ち切り時の振る舞いが決まっていない箇所を違反として返す。
func scanWorkflow(file workflow.File) (scan, error) {
	split, err := workflow.SplitJobs(file.Source)
	if err != nil {
		return scan{}, err
	}

	var result scan
	for _, job := range split.Jobs {
		// reusable workflow を呼ぶジョブには timeout-minutes を書けない。
		if !callsReusableWorkflow(job) {
			result.jobs++
			if !hasJobTimeout(job) {
				result.findings = append(result.findings, lintreport.Finding{
					File: file.Path,
					Line: job.Number,
					Message: fmt.Sprintf(
						"ジョブ `%s` に timeout-minutes がありません（GitHub 既定の 360 分まで走ります）", job.ID,
					),
				})
			}
		}

		for _, step := range workflow.SplitSteps(job) {
			if !callsCommentAction(step) {
				continue
			}
			result.steps++
			result.findings = append(result.findings, checkCommentStep(file.Path, job.ID, step)...)
		}
	}

	return result, nil
}

// checkCommentStep は、コメントを投稿するステップ 1 つの `if:` と `title:` を調べる。
func checkCommentStep(file, jobID string, step workflow.Step) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, problem string) {
		findings = append(findings, lintreport.Finding{
			File:    file,
			Line:    line,
			Message: fmt.Sprintf("ジョブ `%s` の %s ステップ%s", jobID, workflow.CommentAction, problem),
		})
	}

	if condition, ok := conditionOf(step); !ok {
		add(step.Number, "に if: がありません（暗黙の success() で打ち切り時にスキップされます）")
	} else if !reachesCancelled(condition.value) {
		add(condition.line,
			"の if: が打ち切りに到達しません（always() / cancelled() が要ります。failure() は cancelled では false です）")
	}

	if title, ok := titleOf(step); !ok {
		add(step.Number, "に title: がありません（本文だけ書きかけで残った打ち切りを見出しで区別できません）")
	} else if !hasCutOffHeading(title.value) {
		add(title.line, "の title: に打ち切り時の見出しがありません"+
			"（`${{ steps.X.outputs.title || '## ⚠️ …: CUT OFF (no result produced)' }}` の形にしてください）")
	}

	return findings
}

func callsReusableWorkflow(job workflow.Job) bool {
	return anyLineMatches(job.Lines, jobUsesRe)
}

func hasJobTimeout(job workflow.Job) bool {
	return anyLineMatches(job.Lines, jobTimeoutRe)
}

func callsCommentAction(step workflow.Step) bool {
	return anyLineMatches(step.Lines, commentUsesRe)
}

func anyLineMatches(lines []workflow.Line, re *regexp.Regexp) bool {
	return slices.ContainsFunc(lines, func(line workflow.Line) bool { return re.MatchString(line.Text) })
}

// conditionOf はステップの `if:` を読む。複数行に折り返した式は、空白 1 つでつないで返す。
func conditionOf(step workflow.Step) (located, bool) {
	for i, line := range step.Lines {
		m := stepIfRe.FindStringSubmatch(line.Text)
		if m == nil {
			continue
		}

		var parts []string
		if head := strings.TrimSpace(m[1]); !slices.Contains(blockScalarHeads, head) {
			parts = append(parts, head)
		}
		for _, next := range step.Lines[i+1:] {
			if !continuedRe.MatchString(next.Text) {
				break
			}
			parts = append(parts, strings.TrimSpace(next.Text))
		}

		return located{line: line.Number, value: strings.Join(parts, " ")}, true
	}

	return located{}, false
}

// titleOf はステップの入力 `title:` を読む。
func titleOf(step workflow.Step) (located, bool) {
	for _, line := range step.Lines {
		if m := stepTitleRe.FindStringSubmatch(line.Text); m != nil {
			return located{line: line.Number, value: strings.TrimSpace(m[1])}, true
		}
	}

	return located{}, false
}

func reachesCancelled(condition string) bool {
	return reachesCancelledRe.MatchString(condition)
}

func hasCutOffHeading(title string) bool {
	return strings.Contains(title, cutOffHeading)
}

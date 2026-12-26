package main

import (
	"fmt"
	"regexp"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

// cutOffHeading は、投稿のアクションが打ち切りのコメントを見分ける文字列。正本はアクションの側
// （.github/actions/upsert-pr-comment/action.yaml）で、違う文字列の見出しは、後で成功しても消されない。
const cutOffHeading = "CUT OFF (no result produced)"

// cutOffTitleRe は、1 行目が `## ` で始まり cutOffHeading を含む文字列か、それを値に持つ式で始まる title に当たる。
var cutOffTitleRe = regexp.MustCompile(
	`^(?:## [^\n]*|\$\{\{(?:'[^']*'|[^'}])*'## (?:[^'\n]|'')*)` + regexp.QuoteMeta(cutOffHeading),
)

// GitHub Actions の関数名は大文字と小文字を区別しない。failure() は、打ち切られたとき false なので含めない。
var reachesCutOffRe = regexp.MustCompile(
	`(?i)\b(?:always|cancelled)[` + workflow.Space + `]*\([` + workflow.Space + `]*\)`, //nolint:misspell // GitHub の関数名
)

// scan は workflow 1 本以上を調べた結果。jobs と steps は、実際に検査した数。
type scan struct {
	findings []lintreport.Finding
	jobs     int
	steps    int
}

// scanWorkflow は workflow 1 本を調べ、打ち切り時の振る舞いが決まっていない箇所を違反として返す。
func scanWorkflow(file workflow.File) scan {
	var result scan
	for _, job := range file.Jobs {
		// reusable workflow を呼ぶジョブには timeout-minutes を書けない。
		if !job.Field("uses").Exists() {
			result.jobs++
			if !job.Field("timeout-minutes").Exists() {
				result.findings = append(result.findings, lintreport.Finding{
					File: file.Path,
					Line: job.Line,
					Message: fmt.Sprintf(
						"ジョブ `%s` に timeout-minutes がありません（GitHub 既定の 360 分まで走ります）", job.ID,
					),
				})
			}
		}

		for _, step := range job.Steps {
			if !step.Calls(workflow.CommentAction) {
				continue
			}
			result.steps++
			result.findings = append(result.findings, checkCommentStep(file.Path, job.ID, step)...)
		}
	}

	return result
}

func checkCommentStep(file, jobID string, step workflow.Step) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, problem string) {
		findings = append(findings, lintreport.Finding{
			File:    file,
			Line:    line,
			Message: fmt.Sprintf("ジョブ `%s` の %s ステップ%s", jobID, workflow.CommentAction, problem),
		})
	}

	if condition := step.Field("if"); condition.Line == 0 {
		add(step.Line, "に if: がありません（暗黙の success() で打ち切り時にスキップされます）")
	} else if !reachesCutOff(condition.Text()) {
		add(condition.Line,
			"の if: が打ち切りに到達しません（always() / cancelled() が要ります。"+ //nolint:misspell // GitHub の関数名
				"failure() は cancelled では false です）") //nolint:misspell // GitHub の状態名
	}

	if title := step.Field("with").Field("title"); title.Line == 0 {
		add(step.Line, "に title: がありません（本文だけ書きかけで残った打ち切りを見出しで区別できません）")
	} else if !hasCutOffHeading(title.Text()) {
		add(title.Line, "の title: に打ち切り時の見出しがありません"+
			"（`${{ steps.X.outputs.title || '## ⚠️ …: CUT OFF (no result produced)' }}` の形にしてください）")
	}

	return findings
}

func reachesCutOff(condition string) bool {
	return reachesCutOffRe.MatchString(workflow.ConditionCode(condition))
}

func hasCutOffHeading(title string) bool {
	return cutOffTitleRe.MatchString(title)
}

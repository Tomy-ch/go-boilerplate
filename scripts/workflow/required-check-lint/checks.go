package main

import (
	"fmt"
	"slices"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const pullRequestEvent = "pull_request"

var filterKeys = []string{"paths", "paths-ignore", "branches", "branches-ignore"}

// filter は `pull_request` に残った絞り込みのキーと、その行番号。
type filter struct {
	key  string
	line int
}

// checkRequiredChecks は、必須の検査ごとに、報告する job の数と、その workflow の起動条件を調べる。
func checkRequiredChecks(contexts []string, files []workflow.File) []lintreport.Finding {
	var findings []lintreport.Finding
	reported := map[string]int{}

	for _, file := range files {
		for _, job := range file.Jobs {
			if !slices.Contains(contexts, job.ID) {
				continue
			}
			reported[job.ID]++
			findings = append(findings, checkTrigger(job.ID, file)...)
		}
	}

	for _, context := range contexts {
		if count := reported[context]; count != 1 {
			findings = append(findings, lintreport.Finding{
				File:    rulesetFile,
				Line:    1,
				Message: fmt.Sprintf("required context `%s` を報告する job は 1 件必要です（実際: %d）", context, count),
			})
		}
	}

	return findings
}

// checkTrigger は、必須の検査を報告する workflow が `pull_request` で起動し、ブランチやパスで絞り込んでいないかを調べる。
//
// 絞り込みで起動しなかった検査を、GitHub は「該当しない」ではなく「未報告」と読み、merge を止め続ける。
// job の `if:` で飛ばしたものは成功として数える。
func checkTrigger(context string, file workflow.File) []lintreport.Finding {
	filters, ok := pullRequestFilters(file)
	if !ok {
		return []lintreport.Finding{{
			File:    file.Path,
			Line:    1,
			Message: fmt.Sprintf("required context `%s` の workflow に pull_request トリガーがありません", context),
		}}
	}

	findings := make([]lintreport.Finding, 0, len(filters))
	for _, f := range filters {
		findings = append(findings, lintreport.Finding{
			File: file.Path,
			Line: f.line,
			Message: fmt.Sprintf("required context `%s` の pull_request に `%s` が残っています"+
				"（起動しなかった check は未報告のままマージを止めるため、job の if: へ移してください）", context, f.key),
		})
	}

	return findings
}

// pullRequestFilters は `pull_request` に付いた絞り込みを、書かれた順に返す。トリガーが無ければ false を返す。
func pullRequestFilters(file workflow.File) ([]filter, bool) {
	on := file.Root.Field("on")
	if !slices.Contains(on.Names(), pullRequestEvent) {
		return nil, false
	}

	event := on.Field(pullRequestEvent)
	var filters []filter
	for _, key := range event.Names() {
		if slices.Contains(filterKeys, key) {
			filters = append(filters, filter{key: key, line: event.Field(key).Line})
		}
	}

	return filters, true
}

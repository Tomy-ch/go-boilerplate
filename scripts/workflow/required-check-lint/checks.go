package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const trailing = `[ \t]*(?:#[^\r]*)?$`

var (
	onKeyRe          = regexp.MustCompile(`^on:` + trailing)
	pullRequestKeyRe = regexp.MustCompile(`^ {2}pull_request:` + trailing)
	triggerEndRe     = regexp.MustCompile(`^(?:[^` + workflow.Space + `]| {2}[A-Za-z_]+:)`)
	filterKeyRe      = regexp.MustCompile(`^ {4}(paths|paths-ignore|branches|branches-ignore):` + trailing)
)

// filter は `pull_request` に残った絞り込みのキーと、その行番号。
type filter struct {
	key  string
	line int
}

// checkRequiredChecks は、必須の検査ごとに、報告する job の数と、その workflow の起動条件を調べる。
// job を読み取れない workflow があれば、違反ではなくエラーを返す。
func checkRequiredChecks(contexts []string, files []workflow.File) ([]lintreport.Finding, error) {
	var findings []lintreport.Finding
	reported := map[string]int{}

	for _, file := range files {
		split, err := workflow.SplitJobs(file.Source)
		if err != nil {
			return nil, xerrors.Wrap(err, file.Path)
		}
		for _, job := range split.Jobs {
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

	return findings, nil
}

// checkTrigger は、必須の検査を報告する workflow が、pull request で必ず起動するかを調べる。
//
// 絞り込みで起動しなかった検査を、GitHub は「該当しない」ではなく「未報告」と読み、merge を止め続ける。
// job の `if:` で飛ばしたものは成功として数える。
func checkTrigger(context string, file workflow.File) []lintreport.Finding {
	filters, ok := pullRequestFilters(file.Source)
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

// pullRequestFilters は `pull_request` に付いた絞り込みを返す。トリガーそのものが無ければ false を返す。
func pullRequestFilters(source string) ([]filter, bool) {
	lines := strings.Split(source, "\n")

	on := slices.IndexFunc(lines, onKeyRe.MatchString)
	if on == -1 {
		return nil, false
	}
	offset := slices.IndexFunc(lines[on+1:], pullRequestKeyRe.MatchString)
	if offset == -1 {
		return nil, false
	}
	start := on + 1 + offset + 1

	var filters []filter
	for i, line := range lines[start:] {
		if triggerEndRe.MatchString(line) {
			break
		}
		if m := filterKeyRe.FindStringSubmatch(line); m != nil {
			filters = append(filters, filter{key: m[1], line: start + i + 1})
		}
	}

	return filters, true
}

package main

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const pullRequestEvent = "pull_request"

var (
	filterKeys = []string{"paths", "paths-ignore", "branches", "branches-ignore"}
	// defaultTypes は、`types` を書かないときに GitHub が使う種類。
	defaultTypes = []string{"opened", "synchronize", "reopened"}
	// requiredTypes のうち edited は、base の変更で起きる。起動しないと、変える前の base での成功が残る。
	requiredTypes = []string{"opened", "synchronize", "reopened", "edited"}
	// expressionRe は `${{ }}` の式 1 つに当たる。文字列の中の `}}` では終わらない。
	expressionRe = regexp.MustCompile(`\$\{\{(?:'[^']*'|[^'])*?\}\}`)
)

// filter は `pull_request` に残った絞り込みのキーと、その行番号。
type filter struct {
	key  string
	line int
}

// trigger は `pull_request` の起動条件。line は `types`、`pull_request`、`on` のうち、行の分かる最も内側のもの。
type trigger struct {
	filters []filter
	types   []string
	line    int
}

// checkRequiredChecks は、必須の検査ごとに、報告する job の数と、その workflow の起動条件を調べる。
func checkRequiredChecks(contexts []string, files []workflow.File) []lintreport.Finding {
	var findings []lintreport.Finding
	reported := map[string]int{}

	for _, file := range files {
		for _, job := range file.Jobs {
			matched, fixed := reportableContexts(contexts, file, job)
			for _, context := range matched {
				reported[context]++
				findings = append(findings, checkTrigger(context, file)...)
				if !fixed {
					findings = append(findings, lintreport.Finding{
						File: file.Path,
						Line: job.Line,
						Message: fmt.Sprintf("required context `%s` と同じ名前で報告しうる job です（name: を、"+
							"式・matrix・再利用 workflow に左右されない別の名前にしてください）", context),
					})
				}
			}
		}
	}

	for _, context := range contexts {
		if count := reported[context]; count != 1 {
			findings = append(findings, lintreport.Finding{
				File: rulesetFile,
				Line: 1,
				Message: fmt.Sprintf("required context `%s` を報告する job は 1 件必要です"+
					"（実際: %d。name: のある job は、id でなくその名前で報告します）", context, count),
			})
		}
	}

	return findings
}

// reportableContexts は、contexts のうち job が報告しうるものと、報告する名前が決まっているかを返す。
//
// pull_request で起動しない workflow は、ほかから呼ばれるか、手で動かすもの。決まらない名前まで疑うと、
// 必須の検査と関わりのない job を拒んでしまうので、空を返す。
func reportableContexts(contexts []string, file workflow.File, job workflow.Job) ([]string, bool) {
	name, fixed := reportedName(job)
	if _, onPullRequest := pullRequestTrigger(file); !fixed && !onPullRequest {
		return nil, false
	}

	var matched []string
	for _, context := range contexts {
		if name.MatchString(context) {
			matched = append(matched, context)
		}
	}

	return matched, fixed
}

// reportedName は、job が検査の結果を報告する名前に当たる正規表現を返す。`name:` があればその値、無ければ id。
// 実行するまで決まらない部分（式、matrix の値、再利用 workflow の中の job）は何にでも当たるものとし、false も返す。
func reportedName(job workflow.Job) (*regexp.Regexp, bool) {
	name := cmp.Or(job.Field("name").Text(), job.ID)
	literals := expressionRe.Split(name, -1)
	for i, literal := range literals {
		literals[i] = regexp.QuoteMeta(literal)
	}

	pattern, fixed := strings.Join(literals, ".*"), len(literals) == 1
	if job.Field("strategy").Field("matrix").Exists() {
		pattern, fixed = pattern+`(?: \(.*\))?`, false
	}
	if job.Field("uses").Exists() {
		pattern, fixed = pattern+" / .*", false
	}

	return regexp.MustCompile("(?s)^" + pattern + "$"), fixed
}

// checkTrigger は、必須の検査を報告する workflow が、PR の作成、更新、再開、base の変更のすべてで起動し、
// ブランチやパスで絞り込んでいないかを調べる。
//
// 絞り込みで起動しなかった検査を、GitHub は「該当しない」ではなく「未報告」と読み、merge を止め続ける。
// job の `if:` で飛ばしたものは成功として数える。
func checkTrigger(context string, file workflow.File) []lintreport.Finding {
	on, ok := pullRequestTrigger(file)
	if !ok {
		return []lintreport.Finding{{
			File:    file.Path,
			Line:    1,
			Message: fmt.Sprintf("required context `%s` の workflow に pull_request トリガーがありません", context),
		}}
	}

	findings := make([]lintreport.Finding, 0, len(on.filters)+1)
	for _, f := range on.filters {
		findings = append(findings, lintreport.Finding{
			File: file.Path,
			Line: f.line,
			Message: fmt.Sprintf("required context `%s` の pull_request に `%s` が残っています"+
				"（起動しなかった check は未報告のままマージを止めるため、job の if: へ移してください）", context, f.key),
		})
	}

	missing := slices.DeleteFunc(slices.Clone(requiredTypes), func(kind string) bool { return slices.Contains(on.types, kind) })
	if len(missing) > 0 {
		findings = append(findings, lintreport.Finding{
			File: file.Path,
			Line: on.line,
			Message: fmt.Sprintf("required context `%s` の pull_request が %s で起動しません（types: [%s] と書いてください）",
				context, strings.Join(missing, ", "), strings.Join(requiredTypes, ", ")),
		})
	}

	return findings
}

// pullRequestTrigger は `pull_request` の起動条件を返す。トリガーが無ければ false を返す。
func pullRequestTrigger(file workflow.File) (trigger, bool) {
	on := file.Root.Field("on")
	if !slices.Contains(on.Names(), pullRequestEvent) {
		return trigger{}, false
	}

	event := on.Field(pullRequestEvent)
	result := trigger{types: defaultTypes, line: cmp.Or(event.Line, on.Line)}
	if types := event.Field("types"); types.Exists() {
		result.types, result.line = types.Names(), types.Line
	}
	for _, key := range event.Names() {
		if slices.Contains(filterKeys, key) {
			result.filters = append(result.filters, filter{key: key, line: event.Field(key).Line})
		}
	}

	return result, true
}

package main

import (
	"fmt"
	"regexp"
	"slices"

	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const (
	// allowedSecret は、コメントの投稿そのものに要る、Actions が発行する短命のトークン。
	allowedSecret = "GITHUB_TOKEN" //nolint:gosec // G101: secret の名前であって値ではない

	leakReason = "マスキングは tee したファイルに効かず、生値が PR コメントに載ります"
)

var (
	commentUsesRe   = workflow.UsesPattern(workflow.CommentAction)
	expressionRe    = regexp.MustCompile(`(?s)\$\{\{(.*?)\}\}`)
	secretContextRe = regexp.MustCompile(`\bsecrets\b`)
	// GitHub は secret の名前を、属性の形と添字の形の 2 通りで受け付ける。
	secretNameRes = []*regexp.Regexp{
		regexp.MustCompile(`^[` + workflow.Space + `]*\.[` + workflow.Space + `]*([A-Za-z0-9_-]+)`),
		regexp.MustCompile(
			`^[` + workflow.Space + `]*\[[` + workflow.Space + `]*["']([A-Za-z0-9_-]+)["'][` + workflow.Space + `]*\]`,
		),
	}
)

// scan は workflow 1 本以上を調べた結果。jobs は、検査したコメント投稿ジョブの数。
type scan struct {
	findings []lintreport.Finding
	jobs     int
}

// scanWorkflow は workflow 1 本を調べ、渡してはいけない secret の参照を違反として返す。
//
// ジョブの外の参照も、コメントを投稿するジョブがあれば違反になる。トップレベルの `env:` はすべての
// ジョブに届く。
func scanWorkflow(file workflow.File) (scan, error) {
	split, err := workflow.SplitJobs(file.Source)
	if err != nil {
		return scan{}, err
	}

	var result scan
	for _, job := range split.Jobs {
		if !usesCommentAction(job) {
			continue
		}
		result.jobs++
		result.findings = append(result.findings, findSecrets(file.Path, job.Lines, func(secret string) string {
			return fmt.Sprintf("ジョブ `%s` は %s を使うため %s を渡せません（%s）",
				job.ID, workflow.CommentAction, secret, leakReason)
		})...)
	}

	if result.jobs > 0 {
		result.findings = append(result.findings, findSecrets(file.Path, split.Preamble, func(secret string) string {
			return fmt.Sprintf("ワークフロー全体に及ぶ %s は %s を使うジョブにも届きます（%s）",
				secret, workflow.CommentAction, leakReason)
		})...)
	}

	return result, nil
}

// findSecrets は lines の secret の参照ごとに違反を 1 件作る。message は、参照の呼び方から文を組む。
func findSecrets(file string, lines []workflow.Line, message func(secret string) string) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, line := range lines {
		for _, name := range secretReferences(line.Text) {
			findings = append(findings, lintreport.Finding{
				File: file, Line: line.Number, Message: message(describeSecret(name)),
			})
		}
	}

	return findings
}

func usesCommentAction(job workflow.Job) bool {
	return slices.ContainsFunc(job.Lines, func(line workflow.Line) bool {
		return commentUsesRe.MatchString(line.Text)
	})
}

// secretReferences は、text の `${{ }}` の中で参照している、許していない secret の名前を返す。
// `secrets` コンテキスト全体の参照は空文字列で表す。
//
// 別のジョブの `outputs` を経由した参照は、静的には追えない。
func secretReferences(text string) []string {
	var names []string
	for _, expression := range expressionRe.FindAllStringSubmatch(text, -1) {
		for _, at := range secretContextRe.FindAllStringIndex(expression[1], -1) {
			if name := secretName(expression[1][at[1]:]); name != allowedSecret {
				names = append(names, name)
			}
		}
	}

	return names
}

// secretName は、`secrets` の直後に続く rest から secret の名前を読む。名前が無ければ空文字列。
func secretName(rest string) string {
	for _, re := range secretNameRes {
		if m := re.FindStringSubmatch(rest); m != nil {
			return m[1]
		}
	}

	return ""
}

func describeSecret(name string) string {
	if name == "" {
		return "`secrets` コンテキスト全体"
	}

	return "`secrets." + name + "`"
}

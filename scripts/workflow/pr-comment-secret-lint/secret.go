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
	expressionRe = regexp.MustCompile(`(?s)\$\{\{.*?\}\}`)
	// GitHub の式は、コンテキストの名前の大文字と小文字を区別しない。
	secretContextRe = regexp.MustCompile(`(?i)\bsecrets\b`)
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
func scanWorkflow(file workflow.File) scan {
	var result scan
	for _, job := range file.Jobs {
		if !usesCommentAction(job) {
			continue
		}
		result.jobs++
		result.findings = append(result.findings, findSecrets(file, job.Node, func(secret string) string {
			return fmt.Sprintf("ジョブ `%s` は %s を使うため %s を渡せません（%s）",
				job.ID, workflow.CommentAction, secret, leakReason)
		})...)
	}

	if result.jobs > 0 {
		for _, key := range file.Root.Names() {
			if key == "jobs" {
				continue
			}
			result.findings = append(result.findings, findSecrets(file, file.Root.Field(key), func(secret string) string {
				return fmt.Sprintf("ワークフロー全体に及ぶ %s は %s を使うジョブにも届きます（%s）",
					secret, workflow.CommentAction, leakReason)
			})...)
		}
	}

	return result
}

// findSecrets は node の中の secret の参照ごとに違反を 1 件作る。message は、参照の呼び方から文を組む。
func findSecrets(file workflow.File, node workflow.Node, message func(secret string) string) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, value := range node.Scalars() {
		for _, r := range secretReferences(value.Text()) {
			findings = append(findings, lintreport.Finding{
				File:    file.Path,
				Line:    value.LineOf(file.Lines, secretContextRe, r.nth),
				Message: message(describeSecret(r.name)),
			})
		}
	}

	return findings
}

func usesCommentAction(job workflow.Job) bool {
	return slices.ContainsFunc(job.Steps, func(step workflow.Step) bool { return step.Calls(workflow.CommentAction) })
}

// reference は `secrets` コンテキストへの参照 1 つ。name は secret の名前で、コンテキスト全体の参照なら空。
// nth は、値の中で何番目（0 始まり）に現れる `secrets` か。
type reference struct {
	name string
	nth  int
}

// secretReferences は、text の `${{ }}` の中にある、許していない secret の参照を返す。
//
// 別のジョブの `outputs` を経由した参照は、静的には追えない。
func secretReferences(text string) []reference {
	expressions := expressionRe.FindAllStringIndex(text, -1)

	var references []reference
	for nth, at := range secretContextRe.FindAllStringIndex(text, -1) {
		inside := slices.IndexFunc(expressions, func(e []int) bool { return e[0] <= at[0] && at[1] <= e[1] })
		if inside == -1 {
			continue
		}
		if name := secretName(text[at[1]:expressions[inside][1]]); name != allowedSecret {
			references = append(references, reference{name: name, nth: nth})
		}
	}

	return references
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

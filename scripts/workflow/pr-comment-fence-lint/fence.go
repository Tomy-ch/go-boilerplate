package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/workflow"
)

var (
	printsRe = regexp.MustCompile(`(?:^|[` + workflow.Space + `;&|({])(?:echo|printf)[ \t]`)
	// 閉じの後ろには、改行の指定、引用符、リダイレクト、次のコマンド、コメントが続きうる。
	fixedFenceRe = regexp.MustCompile(
		"(?:^|[" + workflow.Space + `'"])(?:\\?` + "`){3,}[A-Za-z0-9_-]*" + `(?:\\n)*['"]?[` + workflow.Space + `]*(?:$|[0-9]?>|[;&|)}#])`,
	)
	// シェルは、関数の宣言を `function` で始める形と、括弧の中や前後に空白を置く形も受け付ける。
	fenceForRe = regexp.MustCompile(
		`^[` + workflow.Space + `]*(?:function[ \t]+fence_for(?:[ \t]*\([ \t]*\)|\b)|fence_for[ \t]*\([ \t]*\))[ \t]*(.*?)[` +
			workflow.Space + `]*$`,
	)
	// シェルの変数展開か printf の変換指定を、バッククォート 1 個の span の中に持つ形。
	interpolatedSpanRe = regexp.MustCompile("`[^`\n]*(?:\\$\\{|\\$[A-Za-z_]|%[-0-9.*]*[sb])[^`\n]*`")
)

var errFenceFor = xerrors.New("fence_for の宣言を読み取れません（`fence_for() {` で始め、`}` だけの行で閉じてください）")

// exclusion は span の検査から外す workflow。name はファイル名、reason は根拠の issue。
type exclusion struct {
	name   string
	reason string
}

type implementation struct {
	file string
	body string
}

// scanWorkflow は workflow 1 本の固定長のフェンスを調べ、違反を返す。
// 除外の一覧に無く、本文をそのまま渡す呼び出しがあるときだけ、ファイル全体の span も調べる。
func scanWorkflow(file workflow.File, exclusions []exclusion) []string {
	var violations []string

	for _, script := range scriptsOf(file) {
		for _, h := range findFixedFences(script) {
			violations = append(violations, fmt.Sprintf(
				"%s:%d: 固定長のフェンスを出力しています。本文がこのフェンスを閉じられます: %s", file.Path, h.Number, h.Text,
			))
		}
	}

	excluded := slices.ContainsFunc(exclusions, func(e exclusion) bool { return e.name == path.Base(file.Path) })
	if excluded || !hasPassThroughCall(file) {
		return violations
	}

	for _, value := range file.Root.Scalars() {
		for _, h := range findInterpolatedSpans(value.TextLines()) {
			violations = append(violations, fmt.Sprintf(
				"%s:%d: 本文素通しの呼び出しがあるワークフローで、inline code span へ値を補間しています。"+
					"値に含まれるバッククォート 1 個が span を閉じ、以降が生 Markdown になります: %s",
				file.Path, h.Number, h.Text,
			))
		}
	}

	return violations
}

// scriptsOf は、file のステップが `run:` で動かすシェルを、書かれた順に返す。
func scriptsOf(file workflow.File) [][]workflow.TextLine {
	var scripts [][]workflow.TextLine
	for _, job := range file.Jobs {
		for _, step := range job.Steps {
			scripts = append(scripts, step.Field("run").TextLines())
		}
	}

	return scripts
}

// extractFenceFors は script が持つ `fence_for` の実装を、宣言の書き方と各行の字下げをそろえて、書かれた順に返す。
// 宣言があるのに本体を取り出せなければ、突き合わせから黙って外さず errFenceFor を返す。
func extractFenceFors(script []workflow.TextLine) ([]string, error) {
	var bodies []string
	for start, line := range script {
		declaration := fenceForRe.FindStringSubmatch(line.Text)
		if declaration == nil {
			continue
		}

		body, closed := functionBody(script[start+1:])
		if declaration[1] != "{" || !closed {
			return nil, xerrors.Wrap(errFenceFor, fmt.Sprintf("%d 行目", line.Number))
		}
		bodies = append(bodies, strings.Join(slices.Concat([]string{"fence_for() {"}, body, []string{"}"}), "\n"))
	}

	return bodies, nil
}

// functionBody は、`{` の次の行から始まる lines のうち、対になる `}` だけの行の手前までを、字下げを除いて返す。
// 行の終わりの `{` と始まりの `}` を対にして数え、対になる行が無ければ false を返す。
func functionBody(lines []workflow.TextLine) ([]string, bool) {
	var body []string
	depth := 1
	for _, line := range lines {
		text := strings.TrimSpace(line.Text)
		if strings.HasPrefix(text, "}") {
			depth--
		}
		if depth == 0 {
			return body, text == "}"
		}
		if strings.HasSuffix(text, "{") {
			depth++
		}
		body = append(body, text)
	}

	return nil, false
}

// compareImplementations は、先頭の実装と一致しない `fence_for` を違反として返す。
func compareImplementations(implementations []implementation) []string {
	var violations []string
	for i, impl := range implementations {
		if i == 0 || impl.body == implementations[0].body {
			continue
		}
		violations = append(violations, fmt.Sprintf(
			"%s: fence_for の実装が %s と一致しません。フェンス長の計算は全複製で同一である必要があります",
			impl.file, implementations[0].file,
		))
	}

	return violations
}

// findFixedFences は、`echo` か `printf` で固定長のフェンスを出力する行を返す。
// フェンスより前に `${` がある行は、値を組み立てる行とみなして除く。
func findFixedFences(script []workflow.TextLine) []workflow.TextLine {
	return findLines(script, func(text string) bool {
		at := fixedFenceRe.FindStringIndex(text)

		return at != nil && printsRe.MatchString(text[:at[0]+1]) && !strings.Contains(text[:at[0]], "${")
	})
}

// findInterpolatedSpans は、inline code span の中へ値を埋め込む行を返す。コメントの行は含めない。
func findInterpolatedSpans(lines []workflow.TextLine) []workflow.TextLine {
	return findLines(lines, func(text string) bool {
		return !strings.HasPrefix(text, "#") && interpolatedSpanRe.MatchString(text)
	})
}

// findLines は、前後の空白を除いた中身が match を満たす行を、除いた形で返す。
func findLines(lines []workflow.TextLine, match func(text string) bool) []workflow.TextLine {
	var found []workflow.TextLine
	for _, line := range lines {
		if text := strings.TrimSpace(line.Text); match(text) {
			found = append(found, workflow.TextLine{Number: line.Number, Text: text})
		}
	}

	return found
}

// hasPassThroughCall は、本文をフェンスで囲ませずに渡す呼び出しがあるかを返す。
func hasPassThroughCall(file workflow.File) bool {
	return slices.ContainsFunc(file.Jobs, func(job workflow.Job) bool {
		return slices.ContainsFunc(job.Steps, func(step workflow.Step) bool {
			return step.Calls(workflow.CommentAction) && !fencesBody(step)
		})
	})
}

// fencesBody は、アクションが本文を囲むと、書かれた値だけから言い切れるステップかを返す。
// アクションは `details-summary` が空なら囲まない。式は空になりうるので、言い切れないものとして扱う。
func fencesBody(step workflow.Step) bool {
	summary := step.Field("with").Field("details-summary").Text()

	return summary != "" && !strings.Contains(summary, "${{")
}

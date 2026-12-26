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
	fixedFenceRe = regexp.MustCompile(
		"(?:^|[" + workflow.Space + "'\"])`{3,}[A-Za-z0-9_-]*['\"]?[" + workflow.Space + "]*$",
	)
	// シェルは、関数の宣言を `function` で始める形と、括弧の中や前後に空白を置く形も受け付ける。
	fenceForRe = regexp.MustCompile(
		`^[` + workflow.Space + `]*(?:function[ \t]+fence_for[ \t]*(?:\([ \t]*\))?|fence_for[ \t]*\([ \t]*\))[ \t]*(.*?)[` +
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

// implementation は、ある workflow が持つ `fence_for` の実装。
type implementation struct {
	file string
	body string
}

// hit は見つけた行の番号（1 始まり）と、前後の空白を除いた中身。
type hit struct {
	line int
	text string
}

// scanWorkflow は workflow 1 本の固定長のフェンスを調べ、違反を返す。
// 除外の一覧に無く、本文をそのまま渡す呼び出しがあるときだけ、ファイル全体の span も調べる。
func scanWorkflow(file workflow.File, exclusions []exclusion) []string {
	var violations []string

	for _, h := range findFixedFences(file.Lines) {
		violations = append(violations, fmt.Sprintf(
			"%s:%d: 固定長のフェンスを出力しています。本文がこのフェンスを閉じられます: %s", file.Path, h.line, h.text,
		))
	}

	excluded := slices.ContainsFunc(exclusions, func(e exclusion) bool { return e.name == path.Base(file.Path) })
	if excluded || !hasPassThroughCall(file) {
		return violations
	}

	for _, h := range findInterpolatedSpans(file.Lines) {
		violations = append(violations, fmt.Sprintf(
			"%s:%d: 本文素通しの呼び出しがあるワークフローで、inline code span へ値を補間しています。"+
				"値に含まれるバッククォート 1 個が span を閉じ、以降が生 Markdown になります: %s",
			file.Path, h.line, h.text,
		))
	}

	return violations
}

// extractFenceFors は `fence_for` の実装を、宣言の書き方と各行の字下げをそろえて、書かれた順に返す。
// 宣言があるのに本体を取り出せなければ、突き合わせから黙って外さず errFenceFor を返す。
func extractFenceFors(lines []string) ([]string, error) {
	var bodies []string
	for start, line := range lines {
		declaration := fenceForRe.FindStringSubmatch(line)
		if declaration == nil {
			continue
		}

		length := slices.IndexFunc(lines[start+1:], func(l string) bool { return strings.TrimSpace(l) == "}" })
		if declaration[1] != "{" || length == -1 {
			return nil, xerrors.Wrap(errFenceFor, fmt.Sprintf("%d 行目", start+1))
		}

		body := []string{"fence_for() {"}
		for _, l := range lines[start+1 : start+1+length] {
			body = append(body, strings.TrimSpace(l))
		}
		bodies = append(bodies, strings.Join(append(body, "}"), "\n"))
	}

	return bodies, nil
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

// findFixedFences は、行末に固定長のフェンスがある `echo` の行を返す。`${` を含む行は除く。
func findFixedFences(lines []string) []hit {
	return findLines(lines, func(text string) bool {
		return strings.HasPrefix(text, "echo ") && !strings.Contains(text, "${") && fixedFenceRe.MatchString(text)
	})
}

// findInterpolatedSpans は、inline code span の中へ値を埋め込む行を返す。コメントの行は含めない。
func findInterpolatedSpans(lines []string) []hit {
	return findLines(lines, func(text string) bool {
		return !strings.HasPrefix(text, "#") && interpolatedSpanRe.MatchString(text)
	})
}

func findLines(lines []string, match func(text string) bool) []hit {
	var hits []hit
	for i, line := range lines {
		if text := strings.TrimSpace(line); match(text) {
			hits = append(hits, hit{line: i + 1, text: text})
		}
	}

	return hits
}

// hasPassThroughCall は、本文をフェンスで囲ませずに渡す呼び出しがあるかを返す。
func hasPassThroughCall(file workflow.File) bool {
	return slices.ContainsFunc(file.Jobs, func(job workflow.Job) bool {
		return slices.ContainsFunc(job.Steps, func(step workflow.Step) bool {
			return step.Calls(workflow.CommentAction) && !fencesBody(step)
		})
	})
}

// fencesBody は、そのステップがアクションに本文を囲ませるかを返す。
//
// アクションが囲むのは、`details-summary` が空でないときだけ。式は空になるかを静的に決められないので、
// 囲まれないものとして扱う。
func fencesBody(step workflow.Step) bool {
	summary := step.Field("with").Field("details-summary").Text()

	return summary != "" && !strings.Contains(summary, "${{")
}

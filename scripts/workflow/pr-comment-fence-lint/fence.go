package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go-boilerplate/scripts/lib/workflow"
)

var (
	fixedFenceRe = regexp.MustCompile(
		"(?:^|[" + workflow.Space + "'\"])`{3,}[A-Za-z0-9_-]*['\"]?[" + workflow.Space + "]*$",
	)
	fenceForRe = regexp.MustCompile(
		`^[` + workflow.Space + `]*fence_for\(\)[` + workflow.Space + `]*\{$`,
	)
	detailsSummaryRe = regexp.MustCompile(`^[ \t]*details-summary:[ \t]*([^\r]*)$`)
	stepBulletRe     = regexp.MustCompile(`^[` + workflow.Space + `]*-[` + workflow.Space + `]`)
	commentUsesRe    = workflow.UsesPattern(workflow.CommentAction)
	// シェルの変数展開か printf の変換指定を、バッククォート 1 個の span の中に持つ形。
	interpolatedSpanRe = regexp.MustCompile("`[^`\n]*(?:\\$\\{|\\$[A-Za-z_]|%[-0-9.*]*[sb])[^`\n]*`")

	emptyValues = []string{"", "''", `""`}
)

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

// scanWorkflow は workflow 1 本を調べ、フェンスと span の違反を返す。
//
// span は、本文をそのまま渡す呼び出しがあるときだけ調べる。`details-summary` を渡す呼び出しでは、
// アクションが本文に合わせてフェンスの長さを決める。
func scanWorkflow(file string, lines []string, exclusions []exclusion) []string {
	var violations []string

	for _, h := range findFixedFences(lines) {
		violations = append(violations, fmt.Sprintf(
			"%s:%d: 固定長のフェンスを出力しています。本文がこのフェンスを閉じられます: %s", file, h.line, h.text,
		))
	}

	excluded := slices.ContainsFunc(exclusions, func(e exclusion) bool { return e.name == path.Base(file) })
	if excluded || !hasPassThroughCall(lines) {
		return violations
	}

	for _, h := range findInterpolatedSpans(lines) {
		violations = append(violations, fmt.Sprintf(
			"%s:%d: 本文素通しの呼び出しがあるワークフローで、inline code span へ値を補間しています。"+
				"値に含まれるバッククォート 1 個が span を閉じ、以降が生 Markdown になります: %s",
			file, h.line, h.text,
		))
	}

	return violations
}

// extractFenceFor は `fence_for` の実装を、各行の字下げを除いて返す。閉じていなければ無いものとして扱う。
func extractFenceFor(lines []string) (string, bool) {
	start := slices.IndexFunc(lines, fenceForRe.MatchString)
	if start == -1 {
		return "", false
	}

	body := []string{strings.TrimSpace(lines[start])}
	for _, line := range lines[start+1:] {
		trimmed := strings.TrimSpace(line)
		body = append(body, trimmed)
		if trimmed == "}" {
			return strings.Join(body, "\n"), true
		}
	}

	return "", false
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

// findFixedFences は、固定長のフェンスを出力する `echo` の行を返す。変数で組んだ行は含めない。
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
func hasPassThroughCall(lines []string) bool {
	for i, line := range lines {
		if commentUsesRe.MatchString(line) && !isFenced(lines, i) {
			return true
		}
	}

	return false
}

// isFenced は、at 行目の `uses:` と同じステップの中に、本文を囲ませる `details-summary` があるかを返す。
func isFenced(lines []string, at int) bool {
	stepIndent := stepIndentOf(lines, at)

	for _, line := range lines[at+1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}

		indent := indentOf(line)
		if indent < stepIndent || (indent == stepIndent && stepBulletRe.MatchString(line)) {
			return false
		}
		if fencesBody(line) {
			return true
		}
	}

	return false
}

// stepIndentOf は、at 行目を含むステップを開いた `-` の桁を返す。
//
// `uses:` の桁で測ると、`- uses:` で始まるステップの終わりを見落とし、次のステップの
// `details-summary` を自分のものとして拾う。
func stepIndentOf(lines []string, at int) int {
	for i := at; i >= 0; i-- {
		if stepBulletRe.MatchString(lines[i]) {
			return indentOf(lines[i])
		}
	}

	return 0
}

func indentOf(line string) int {
	return utf8.RuneCountInString(line) - utf8.RuneCountInString(strings.TrimLeftFunc(line, unicode.IsSpace))
}

// fencesBody は、その行がアクションに本文を囲ませるかを返す。
//
// アクションが囲むのは、`details-summary` が空でないときだけ。式は空になるかを静的に決められないので、
// 囲まれないものとして扱う。
func fencesBody(line string) bool {
	m := detailsSummaryRe.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	value := strings.TrimSpace(m[1])

	return !slices.Contains(emptyValues, value) && !strings.Contains(value, "${{")
}

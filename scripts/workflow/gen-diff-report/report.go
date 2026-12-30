package main

import (
	"regexp"
	"slices"
	"strings"
)

const (
	causeOutside cause = iota
	causeUnknown
	causeSource
	causeGenerator
	causeArtifact
)

const (
	// 閉じるフェンスまで投稿の上限に収まる長さ。.github/workflows/README.md の PR comment fencing を参照。
	listLimit = 40000
	minFence  = 3

	regenerate = "Run `%COMMAND%` locally and commit the changes."
)

var backticks = regexp.MustCompile("`+")

type cause int

// classify は、PR が変えたパスから、差分の原因を推し量る。
func classify(want rules, changed []string, drifted []drift) cause {
	switch {
	case slices.ContainsFunc(changed, func(rel string) bool {
		return want.source.MatchString(rel) && !want.generated.MatchString(rel) && !want.generator.MatchString(rel)
	}):
		return causeSource
	case slices.ContainsFunc(changed, want.generator.MatchString):
		return causeGenerator
	case slices.ContainsFunc(drifted, func(item drift) bool {
		return want.generated.MatchString(item.path) && slices.Contains(changed, item.path)
	}):
		return causeArtifact
	default:
		return causeOutside
	}
}

func describe(want rules, why cause, drifted []drift) (string, string) {
	fill := strings.NewReplacer("%LABEL%", want.label, "%SOURCE%", want.sourceName, "%COMMAND%", want.command).Replace

	if len(drifted) == 0 {
		return fill("## ✅ No differences in %LABEL% were detected"), fill("No differences in %LABEL% were detected.\n")
	}

	title, text := explain(why)
	paragraphs := []string{fill(text)}

	if want.note != "" {
		paragraphs = append(paragraphs, want.note)
	}

	if slices.ContainsFunc(drifted, func(item drift) bool { return item.status == "D" }) {
		paragraphs = append(
			paragraphs,
			"A file marked `D` is committed, but no generator writes it any more. Delete it, or restore what generated it.",
		)
	}

	return fill(title), strings.Join(append(paragraphs, fencedList(drifted)), "\n\n") + "\n"
}

func explain(why cause) (string, string) {
	const detected = "## 🧾 Differences in %LABEL% have been detected"

	switch why {
	case causeUnknown:
		return detected, "The committed output does not match what the generator produces. " +
			"What changed could not be read, so the cause is unknown. " + regenerate
	case causeSource:
		return detected, "This PR changes %SOURCE%, but the committed output does not match it. " + regenerate
	case causeGenerator:
		return detected, "This PR changes how the output is generated, and the committed output does not match it. " + regenerate
	case causeArtifact:
		return "## ✋ %LABEL% does not match its generator", "This PR changes the generated output without changing %SOURCE% or the generator, " +
			"and regenerating gives a different result. Generated files must not be hand-edited (see `AGENTS.md`). " +
			"Discard the edit, run `%COMMAND%` so the output comes from the generator, and commit that instead."
	default:
		return "## ⚠️ Drift in %LABEL% detected (source unchanged)", "This PR does not modify %SOURCE% or the generator, " +
			"so the cause may be outside it (for example, stale generated output on the base). " +
			"Run `%COMMAND%` locally and commit the changes, or merge the base once it is fixed there."
	}
}

// fencedList は、差分の一覧を、中のどのバッククォートの並びよりも長いフェンスで囲む。
func fencedList(drifted []drift) string {
	var list strings.Builder

	for _, item := range drifted {
		line := item.status + " " + item.path + "\n"
		if list.Len()+len(line) > listLimit {
			list.WriteString("... (file list truncated)\n")

			break
		}

		list.WriteString(line)
	}

	longest := minFence - 1
	for _, run := range backticks.FindAllString(list.String(), -1) {
		longest = max(longest, len(run))
	}

	fence := strings.Repeat("`", longest+1)

	return fence + "text\n" + list.String() + fence
}

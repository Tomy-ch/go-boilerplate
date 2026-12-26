package main

import (
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/space"
	"go-boilerplate/scripts/setup/lib/textline"
)

const upstreamModule = "go-" + "boilerplate"

type identity struct {
	module     string
	repository string
	holder     string
	year       string
	owners     string
}

type tree struct {
	goMod      string
	license    string
	codeowners string
	readme     string
	openapi    string
	leftovers  []string
}

func findFailures(got tree, want identity) []string {
	return slices.Concat(
		moduleFailures(got.goMod, want.module),
		leftoverFailures(got.leftovers),
		licenseFailures(got.license, want),
		codeownersFailures(got.codeowners, want.owners),
		repositoryFailures(got, want.repository),
	)
}

func moduleFailures(goMod, want string) []string {
	var failures []string

	declared := false
	for line := range strings.SplitSeq(goMod, "\n") {
		declared = declared || strings.TrimSuffix(line, "\r") == "module "+want
	}

	if !declared {
		failures = append(failures, "go.mod の module が "+want+" になっていません")
	}

	if want != upstreamModule && strings.Contains(goMod, upstreamModule) {
		failures = append(failures, "go.mod に "+upstreamModule+" が残っています")
	}

	return failures
}

func leftoverFailures(leftovers []string) []string {
	if len(leftovers) == 0 {
		return nil
	}

	return []string{upstreamModule + " を参照している箇所が残っています: " + strings.Join(leftovers, ", ")}
}

func licenseFailures(license string, expected identity) []string {
	want := "Copyright (c) " + expected.year + " " + expected.holder
	if textline.Contains(license, want) {
		return nil
	}

	return []string{`LICENSE に "` + want + `" の行がありません`}
}

func codeownersFailures(codeowners, owners string) []string {
	var stale []string

	rules := 0

	for raw := range strings.SplitSeq(codeowners, "\n") {
		line := space.Trim(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		rules++

		if !isOwnedBy(line, strings.Fields(owners)) {
			stale = append(stale, line)
		}
	}

	switch {
	case rules == 0:
		return []string{"CODEOWNERS にルールが 1 件もありません（検査が的を外しています）"}
	case len(stale) > 0:
		return []string{"CODEOWNERS に所有者が " + owners + " でないルールがあります: " + strings.Join(stale, " / ")}
	default:
		return nil
	}
}

// isOwnedBy は、ルールの行の所有者がちょうど owners かを返す。
func isOwnedBy(rule string, owners []string) bool {
	fields := strings.Fields(rule)
	if comment := slices.IndexFunc(fields, func(field string) bool { return strings.HasPrefix(field, "#") }); comment >= 0 {
		fields = fields[:comment]
	}

	pattern := len(fields) - len(owners)
	if pattern < 1 || !slices.Equal(fields[pattern:], owners) {
		return false
	}

	// 空白をエスケープしたパターンは複数の語に分かれる。エスケープで続いていない語は、余分な所有者。
	return !slices.ContainsFunc(fields[:pattern-1], func(field string) bool { return !endsEscaping(field) })
}

// endsEscaping は、field の末尾が次の文字をエスケープしているかを返す。\\ は \ そのものを表す。
func endsEscaping(field string) bool {
	return strings.HasSuffix(strings.ReplaceAll(field, `\\`, ""), `\`)
}

func repositoryFailures(got tree, repository string) []string {
	var failures []string

	if !refersTo(got.readme, repository) {
		failures = append(failures, "README に "+repository+" への参照がありません")
	}

	if !refersTo(got.openapi, repository) {
		failures = append(failures, "openapi.yaml に "+repository+" への参照がありません")
	}

	return failures
}

// refersTo は、content が repository を指しているかを返す。名前の前後に文字が続くものは別のリポジトリとみなす。
func refersTo(content, repository string) bool {
	return regexp.MustCompile(`(?:^|[^0-9A-Za-z_.-])` + regexp.QuoteMeta(repository) + `(?:\.git)?(?:[^0-9A-Za-z_.-]|$)`).MatchString(content)
}

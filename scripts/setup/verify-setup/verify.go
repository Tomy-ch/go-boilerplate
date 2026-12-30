package main

import (
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/appmetadata"
	"go-boilerplate/scripts/setup/lib/codeowners"
	"go-boilerplate/scripts/setup/lib/space"
	"go-boilerplate/scripts/setup/lib/textline"
)

const upstreamModule = "go-" + "boilerplate"

type identity struct {
	module     string
	repository string
	metadata   appmetadata.Values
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
	metadata   []metadataLine
}

type metadataLine struct {
	field appmetadata.Field
	got   string
	found bool
}

func findFailures(got tree, want identity) []string {
	return slices.Concat(
		moduleFailures(got.goMod, want.module),
		leftoverFailures(got.leftovers),
		licenseFailures(got.license, want),
		codeownersFailures(got.codeowners, want.owners),
		repositoryFailures(got, want.repository),
		metadataFailures(got.metadata),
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

func codeownersFailures(content, owners string) []string {
	var stale, unreadable []string

	want := strings.FieldsFunc(owners, space.Is)
	rules := 0

	for raw := range strings.SplitSeq(content, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		rule, kind := codeowners.Parse(line)

		switch {
		case kind == codeowners.Unreadable:
			unreadable = append(unreadable, space.Trim(line))
		case kind == codeowners.Owned && !slices.Equal(rule.Owners, want):
			stale = append(stale, space.Trim(line))
		}

		if kind != codeowners.Unowned {
			rules++
		}
	}

	if rules == 0 {
		return []string{"CODEOWNERS に所有者を持つルールが 1 件もありません（検査が的を外しています）"}
	}

	var failures []string

	if len(stale) > 0 {
		failures = append(failures, "CODEOWNERS に所有者が "+owners+" でないルールがあります: "+strings.Join(stale, " / "))
	}

	if len(unreadable) > 0 {
		failures = append(failures, "CODEOWNERS に所有者を読み取れない行があります: "+strings.Join(unreadable, " / "))
	}

	return failures
}

func metadataFailures(lines []metadataLine) []string {
	var failures []string

	named := false

	for _, line := range lines {
		named = named || line.field.Name == appmetadata.AppName

		want := `"` + line.field.Line.Text + `"`

		switch {
		case !line.found:
			failures = append(failures, line.field.File+" に "+line.field.Name+" の行がありません（期待する行: "+want+"）")
		case line.got != line.field.Line.Text:
			failures = append(failures, line.field.File+" の "+line.field.Name+" が違います（期待する行: "+want+"）")
		}
	}

	if !named {
		failures = append(failures, appmetadata.AppName+" を書くファイルが 1 つもありません（検査が的を外しています）")
	}

	return failures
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

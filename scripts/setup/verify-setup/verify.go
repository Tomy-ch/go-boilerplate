package main

import (
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/space"
)

// モジュール名の置換がこのファイルも書き換えるので、探す名前は分けて書く。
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
		licenseFailures(got.license, want.holder, want.year),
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

func licenseFailures(license, holder, year string) []string {
	want := "Copyright (c) " + year + " " + holder
	if strings.Contains(license, want) {
		return nil
	}

	return []string{`LICENSE に "` + want + `" がありません`}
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

		if !strings.Contains(line, owners) {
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

func repositoryFailures(got tree, repository string) []string {
	var failures []string

	if !strings.Contains(got.readme, repository) {
		failures = append(failures, "README に "+repository+" への参照がありません")
	}

	if !strings.Contains(got.openapi, repository) {
		failures = append(failures, "openapi.yaml に "+repository+" への参照がありません")
	}

	return failures
}

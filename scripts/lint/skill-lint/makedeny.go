package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	claudeSettings = ".claude/settings.json"
	codexRules     = ".codex/rules"
	codexMakeRules = codexRules + "/make-safety.rules"

	claudeSide = "Claude"
	codexSide  = "Codex"

	setupTargetPrefix = "setup-"

	anyStem = "\x00"
)

type makeDeny func(target string) bool

type oneSidedDeny struct {
	target   string
	deniedBy string
	reason   string
}

func inspectMakeDenies(repo *repository, declared []oneSidedDeny) ([]finding, error) {
	claude, err := repo.claudeMakeDeny()
	if err != nil {
		return nil, err
	}

	codex, unreadable, err := repo.codexMakeDeny()
	if err != nil || len(unreadable) > 0 {
		return unreadable, err
	}

	return slices.Concat(
		checkMakeDenies(repo.makeTargets, claude, codex, declared),
		checkOneSidedDenies(repo.makeTargets, declared),
	), nil
}

func (r *repository) claudeMakeDeny() (makeDeny, error) {
	content, err := r.readIfPresent(claudeSettings)
	if err != nil {
		return nil, err
	}

	var settings struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}

	if content != nil {
		if err := json.Unmarshal([]byte(*content), &settings); err != nil {
			return nil, xerrors.Wrap(err, "failed to parse "+claudeSettings)
		}
	}

	var patterns []*regexp.Regexp

	for _, rule := range settings.Permissions.Deny {
		if pattern, ok := claudeCommandPattern(rule); ok {
			patterns = append(patterns, pattern)
		}
	}

	return func(target string) bool {
		return slices.ContainsFunc(patterns, func(p *regexp.Regexp) bool { return p.MatchString("make " + target) })
	}, nil
}

func claudeCommandPattern(rule string) (*regexp.Regexp, bool) {
	command, isBash := strings.CutPrefix(rule, "Bash(")
	command, isClosed := strings.CutSuffix(command, ")")

	if !isBash || !isClosed {
		return nil, false
	}

	if prefix, ok := strings.CutSuffix(command, ":*"); ok {
		command = prefix + " *"
	}

	arguments := ""
	if prefix, ok := strings.CutSuffix(command, " *"); ok && !strings.Contains(prefix, "*") {
		command, arguments = prefix, "(?: .*)?"
	}

	literals := strings.Split(command, "*")
	for i, literal := range literals {
		literals[i] = regexp.QuoteMeta(literal)
	}

	return regexp.MustCompile("^" + strings.Join(literals, ".*") + arguments + "$"), true
}

func (r *repository) codexMakeDeny() (makeDeny, []finding, error) {
	files, err := r.filesUnder(codexRules, ".rules", func(string) bool { return false })
	if err != nil {
		return nil, nil, err
	}

	var (
		rules      []codexRule
		unreadable []finding
	)

	for _, file := range files {
		content, err := r.read(file)
		if err != nil {
			return nil, nil, err
		}

		parsed, line := parseCodexRules(content)
		if line > 0 {
			unreadable = append(unreadable, finding{
				file, line, crossEnvRule,
				"規則を読み取れません（`" + codexRuleFunction + "` に、文字列と、1 段までの入れ子の並びだけを渡し、`decision` を必ず書いてください）",
			})
		}

		rules = append(rules, parsed...)
	}

	return func(target string) bool {
		return slices.ContainsFunc(rules, func(rule codexRule) bool { return rule.forbids("make", target) })
	}, unreadable, nil
}

func checkMakeDenies(targets *makeTargetIndex, claude, codex makeDeny, declared []oneSidedDeny) []finding {
	var findings []finding

	for _, target := range targets.names() {
		at := slices.IndexFunc(declared, func(d oneSidedDeny) bool { return d.target == target })

		for _, form := range targets.forms(target) {
			probe := strings.ReplaceAll(form, "%", anyStem)
			deniedBy := denyingSide(claude(probe), codex(probe))

			switch {
			case at >= 0 && deniedBy != declared[at].deniedBy:
				problem := fmt.Sprintf(
					"は、`make %s` が %s だけの禁止ではないので、実態と合いません（登録を直すか、削除してください）",
					form, declared[at].deniedBy,
				)
				findings = append(findings, staleOneSidedDeny(declared[at], problem))
			case at < 0 && deniedBy != "":
				findings = append(findings, missingMakeDeny(form, deniedBy))
			}
		}
	}

	return findings
}

func denyingSide(claude, codex bool) string {
	switch {
	case claude == codex:
		return ""
	case claude:
		return claudeSide
	default:
		return codexSide
	}
}

func missingMakeDeny(target, deniedBy string) finding {
	file := codexMakeRules
	if deniedBy == codexSide {
		file = claudeSettings
	}

	return finding{
		file, 1, crossEnvRule,
		fmt.Sprintf("`make %s` を禁止しているのは %s だけです\n"+
			"      両方の規則をそろえるか、意図した差なら %s の `oneSidedDenies` へ理由付きで登録してください",
			target, deniedBy, allowlistFile),
	}
}

func checkOneSidedDenies(targets *makeTargetIndex, declared []oneSidedDeny) []finding {
	var findings []finding

	names := targets.names()

	for _, deny := range declared {
		if trimSpace(deny.reason) == "" {
			findings = append(findings, staleOneSidedDeny(deny, "に理由がありません（理由なしの片側だけの禁止は認めません）"))
		}

		if !slices.Contains(names, deny.target) && !strings.HasPrefix(deny.target, setupTargetPrefix) {
			findings = append(findings, staleOneSidedDeny(deny, "という make ターゲットはありません（登録を削除してください）"))
		}
	}

	return findings
}

func staleOneSidedDeny(deny oneSidedDeny, problem string) finding {
	return finding{allowlistFile, 1, crossEnvRule, "`oneSidedDenies` の `" + deny.target + "` " + problem}
}

package main

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

const (
	entryFile         = "SKILL.md"
	codexMetadataFile = "agents/openai.yaml"

	claudeSkills = ".claude/skills"
	claudeAgents = ".claude/agents"
	codexSkills  = ".codex/skills"
	codexAgents  = ".codex/agents"

	claudeAgentSuffix = ".md"
	codexAgentSuffix  = ".toml"

	crossEnvRule    = "cross-env"
	frontmatterRule = "frontmatter"
	structureRule   = "structure"
)

func checkFrontmatter(file, content, expectedName string) []finding {
	lines, ok := splitFrontmatter(content)
	if !ok {
		return []finding{{file, 1, frontmatterRule, "frontmatter (`---` で囲まれたブロック) がありません"}}
	}

	var findings []finding

	keys := parseFrontmatterKeys(lines)
	for _, required := range []string{"name", "description"} {
		if keys[required] == "" {
			findings = append(findings, finding{
				file, 1, frontmatterRule, "frontmatter に `" + required + "` がありません（または空です）",
			})
		}
	}

	if name := keys["name"]; name != "" && name != expectedName {
		findings = append(findings, finding{
			file, 1, frontmatterRule, fmt.Sprintf("frontmatter の `name: %s` が配置名 `%s` と一致しません", name, expectedName),
		})
	}

	return findings
}

func checkCodexSkillFiles(skillDir string, hasEntry, hasMetadata bool) []finding {
	var findings []finding

	if !hasEntry {
		findings = append(findings, missingEntry(skillDir))
	}

	if !hasMetadata {
		findings = append(findings, finding{
			skillDir, 1, structureRule, "`" + codexMetadataFile + "`（Codex UI メタデータ）がありません",
		})
	}

	return findings
}

func missingEntry(skillDir string) finding {
	return finding{skillDir, 1, structureRule, "`" + entryFile + "` がありません"}
}

func checkSkillParity(claude, codex []string, allowed []declaredSkill) []finding {
	return slices.Concat(
		missingSkills(claude, codex, allowed, claudeSkills, codexSkills),
		missingSkills(codex, claude, allowed, codexSkills, claudeSkills),
	)
}

func missingSkills(names, others []string, allowed []declaredSkill, from, to string) []finding {
	var findings []finding

	for _, name := range onlyIn(names, others) {
		if isDeclared(allowed, name) {
			continue
		}

		findings = append(findings, finding{
			path.Join(from, name), 1, crossEnvRule,
			fmt.Sprintf("対応する `%s/` がありません\n"+
				"      移植するなら `sync-ai` を実行し、意図的に片側だけへ置くなら %s の `platformOnlySkills` へ理由付きで登録してください",
				path.Join(to, name), allowlistFile),
		})
	}

	return findings
}

func checkAgentParity(claude, codex []string) []finding {
	claudeOnly, codexOnly := onlyIn(claude, codex), onlyIn(codex, claude)
	findings := make([]finding, 0, len(claudeOnly)+len(codexOnly))

	for _, name := range claudeOnly {
		findings = append(findings, missingAgent(
			path.Join(claudeAgents, name+claudeAgentSuffix), path.Join(codexAgents, name+codexAgentSuffix),
		))
	}

	for _, name := range codexOnly {
		findings = append(findings, missingAgent(
			path.Join(codexAgents, name+codexAgentSuffix), path.Join(claudeAgents, name+claudeAgentSuffix),
		))
	}

	return findings
}

func missingAgent(file, counterpart string) finding {
	return finding{file, 1, crossEnvRule, "対応する `" + counterpart + "` がありません"}
}

func checkAllowlist(claude, codex []string, allowed []declaredSkill) []finding {
	var findings []finding

	report := func(name, problem string) {
		findings = append(findings, finding{
			allowlistFile, 1, crossEnvRule, "`platformOnlySkills` の `" + name + "` " + problem,
		})
	}

	for _, skill := range allowed {
		if trimSpace(skill.reason) == "" {
			report(skill.name, "に理由がありません（理由なしの片側運用は認めません）")
		}

		inClaude, inCodex := slices.Contains(claude, skill.name), slices.Contains(codex, skill.name)

		switch {
		case inClaude && inCodex:
			report(skill.name, "は両環境に存在します（移植済みなので登録を削除してください）")
		case !inClaude && !inCodex:
			report(skill.name, "はどちらの環境にも存在しません（登録を削除してください）")
		}
	}

	return findings
}

func isDeclared(skills []declaredSkill, name string) bool {
	return slices.ContainsFunc(skills, func(skill declaredSkill) bool { return skill.name == name })
}

func onlyIn(names, others []string) []string {
	var only []string

	for _, name := range names {
		if !slices.Contains(others, name) {
			only = append(only, name)
		}
	}

	return only
}

func isClaudeAgent(name string) bool {
	if strings.HasSuffix(name, ".ja.md") { // doc-pair:line
		return false // doc-pair:line
	} // doc-pair:line

	return strings.HasSuffix(name, claudeAgentSuffix)
}

func isCodexAgent(name string) bool { return strings.HasSuffix(name, codexAgentSuffix) }

func agentName(file string) string {
	if name, ok := strings.CutSuffix(file, claudeAgentSuffix); ok {
		return name
	}

	return strings.TrimSuffix(file, codexAgentSuffix)
}

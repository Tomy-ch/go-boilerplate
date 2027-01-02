// Package main は、スキルとエージェントの定義が、参照先・環境どうしの対応・決まった形のとおりかを検査するツール。
package main

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"slices"

	"go-boilerplate/pkg/xerrors"
)

const (
	claudeDir = ".claude"
	codexDir  = ".codex"
)

var errNoClaudeDir = xerrors.New("✘ skill-lint: " + claudeDir + "/ が見つかりません（リポジトリルートで実行してください）")

type inspection struct {
	claude   environment
	codex    environment
	findings []finding
}

type environment struct {
	skills   []string
	agents   []string
	markdown []string
}

type findingsError inspection

func (e findingsError) Error() string {
	return fmt.Sprintf("✘ skill-lint: %d 件の違反\n\n%s\n\n検査 %s 中 %d 件 NG",
		len(e.findings), formatFindings(e.findings), inspection(e).summary(), len(e.findings))
}

func (i inspection) summary() string {
	return i.claude.summary(claudeDir) + "、" + i.codex.summary(codexDir)
}

func (e environment) summary(dir string) string {
	return fmt.Sprintf("%s %d スキル / %d エージェント / %d Markdown", dir, len(e.skills), len(e.agents), len(e.markdown))
}

func main() {
	log.SetFlags(0)

	if err := run(os.DirFS("."), os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(files fs.FS, stdout io.Writer) error {
	repo, err := openRepository(files)
	if err != nil {
		return err
	}

	if !repo.exists(claudeDir) {
		return errNoClaudeDir
	}

	result, err := inspect(repo)
	if err != nil {
		return err
	}

	if len(result.findings) > 0 {
		return findingsError(result)
	}

	_, err = fmt.Fprintf(stdout, "✓ skill-lint: %s すべて OK\n", result.summary())

	return xerrors.Wrap(err, "failed to write result")
}

func inspect(repo *repository) (inspection, error) {
	claude, err := repo.environment(claudeDir, isClaudeAgent)
	if err != nil {
		return inspection{}, err
	}

	codex, err := repo.environment(codexDir, isCodexAgent)
	if err != nil {
		return inspection{}, err
	}

	parity := func(*repository, environment) ([]finding, error) {
		return slices.Concat(
			checkSkillParity(claude.skills, codex.skills, platformOnlySkills),
			checkAgentParity(claude.agents, codex.agents),
			checkAllowlist(claude.skills, codex.skills, platformOnlySkills),
		), nil
	}

	makeDenies := func(repo *repository, _ environment) ([]finding, error) {
		return inspectMakeDenies(repo, oneSidedDenies)
	}

	checks := []struct {
		inspect func(*repository, environment) ([]finding, error)
		target  environment
	}{
		{inspectClaudeSkills, claude},
		{inspectClaudeAgents, claude},
		{inspectCodexSkills, codex},
		{inspectCodexAgents, codex},
		{parity, claude},
		{makeDenies, claude},
		{inspectClaudeMarkdown, claude},
		{inspectCodexMarkdown, codex},
	}

	var findings []finding

	for _, check := range checks {
		found, err := check.inspect(repo, check.target)
		if err != nil {
			return inspection{}, err
		}

		findings = append(findings, found...)
	}

	return inspection{claude: claude, codex: codex, findings: findings}, nil
}

func (r *repository) environment(dir string, isAgent func(string) bool) (environment, error) {
	skills, err := r.list(path.Join(dir, "skills"), fs.DirEntry.IsDir)
	if err != nil {
		return environment{}, err
	}

	agents, err := r.list(path.Join(dir, "agents"), func(entry fs.DirEntry) bool { return isAgent(entry.Name()) })
	if err != nil {
		return environment{}, err
	}

	markdown, err := r.markdown(dir)
	if err != nil {
		return environment{}, err
	}

	for i, file := range agents {
		agents[i] = agentName(file)
	}

	return environment{
		skills:   slices.DeleteFunc(skills, func(name string) bool { return isDeclared(externalSkills, name) }),
		agents:   agents,
		markdown: markdown,
	}, nil
}

func inspectClaudeSkills(repo *repository, claude environment) ([]finding, error) {
	var findings []finding

	for _, name := range claude.skills {
		file := path.Join(claudeSkills, name, entryFile)

		content, err := repo.readIfPresent(file)
		if err != nil {
			return nil, err
		}

		if content == nil {
			findings = append(findings, missingEntry(path.Join(claudeSkills, name)))

			continue
		}

		findings = append(findings, checkFrontmatter(file, *content, name)...)

		// doc-pair:begin
		translation, err := repo.readIfPresent(path.Join(claudeSkills, name, translationFile))
		if err != nil {
			return nil, err
		}

		findings = append(findings, checkTranslationPair(file, *content, translation)...)
		// doc-pair:end
	}

	return findings, nil
}

func inspectClaudeAgents(repo *repository, claude environment) ([]finding, error) {
	var findings []finding

	for _, name := range claude.agents {
		file := path.Join(claudeAgents, name+claudeAgentSuffix)

		content, err := repo.read(file)
		if err != nil {
			return nil, err
		}

		findings = append(findings, checkFrontmatter(file, content, name)...)
	}

	return findings, nil
}

func inspectClaudeMarkdown(repo *repository, claude environment) ([]finding, error) {
	return inspectMarkdown(repo, claude, claudeSkills, func(string) bool { return true })
}

func inspectCodexMarkdown(repo *repository, codex environment) ([]finding, error) {
	return inspectMarkdown(repo, codex, codexSkills, isCodexReferenceSource)
}

func isCodexReferenceSource(file string) bool {
	// doc-pair:replace-begin
	return !isTranslation(file)
	// doc-pair:replace-with
	// = return file != ""
	// doc-pair:replace-end
}

func inspectMarkdown(repo *repository, env environment, skillsDir string, checksReferences func(string) bool) ([]finding, error) {
	sections, err := repo.sections(skillsDir, env.skills)
	if err != nil {
		return nil, err
	}

	var findings []finding

	for _, file := range env.markdown {
		content, err := repo.read(file)
		if err != nil {
			return nil, err
		}

		if checksReferences(file) {
			findings = append(findings, checkReferences(file, content, repo)...)
		}

		findings = append(findings, checkSectionReferences(file, content, sections)...)
	}

	return findings, nil
}

func (r *repository) sections(skillsDir string, skills []string) (sectionIndex, error) {
	index := sectionIndex{}

	for _, name := range skills {
		file := path.Join(skillsDir, name, entryFile)

		present, err := r.isFile(file)
		if err != nil {
			return nil, err
		}

		if !present {
			continue
		}

		content, err := r.read(file)
		if err != nil {
			return nil, err
		}

		index[name] = numberedSections(content)
	}

	return index, nil
}

func inspectCodexSkills(repo *repository, codex environment) ([]finding, error) {
	var findings []finding

	for _, name := range codex.skills {
		skillDir := path.Join(codexSkills, name)
		file := path.Join(skillDir, entryFile)

		hasEntry, err := repo.isFile(file)
		if err != nil {
			return nil, err
		}

		hasMetadata, err := repo.isFile(path.Join(skillDir, codexMetadataFile))
		if err != nil {
			return nil, err
		}

		findings = append(findings, checkCodexSkillFiles(skillDir, hasEntry, hasMetadata)...)

		// doc-pair:begin
		if !hasEntry {
			continue
		}

		content, err := repo.read(file)
		if err != nil {
			return nil, err
		}

		translation, err := repo.readIfPresent(path.Join(skillDir, translationFile))
		if err != nil {
			return nil, err
		}

		findings = append(findings, checkTranslationPair(file, content, translation)...)
		// doc-pair:end
	}

	return findings, nil
}

func inspectCodexAgents(repo *repository, codex environment) ([]finding, error) {
	var findings []finding

	for _, name := range codex.agents {
		file := path.Join(codexAgents, name+codexAgentSuffix)

		present, err := repo.isFile(file)
		if err != nil {
			return nil, err
		}

		if !present {
			findings = append(findings, finding{file, 1, structureRule, "`" + path.Base(file) + "` がファイルではありません"})
		}
	}

	return findings, nil
}

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	coreDeclaration = ".agents/cluster/core.toml"
	coreRule        = "cluster-core"
)

var (
	coreSkills = []string{"cluster-bootstrap", "cluster-lead", "cluster-worker"}

	coreLinePattern = regexp.MustCompile(`^"([^"\\]+)"` + space + `*=` + space + `*"([0-9a-f]{64})"$`)
)

type coreDocument struct {
	file    string
	content []byte
}

type coreHashEntry struct {
	file string
	hash string
}

func isCoreDocument(file string) bool {
	inCoreSkill := slices.ContainsFunc(coreSkills, func(skill string) bool {
		return strings.HasPrefix(file, path.Join(claudeSkills, skill)+"/")
	})
	name := path.Base(file)

	return inCoreSkill && strings.HasSuffix(name, ".md") && !strings.HasSuffix(name, ".ja.md") &&
		name != "local.md" && !strings.HasPrefix(name, "local-")
}

func coreHash(file string, content []byte) string {
	body := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))

	isEntry := slices.ContainsFunc(coreSkills, func(skill string) bool {
		return strings.HasSuffix(file, path.Join("/skills", skill, entryFile))
	})
	if isEntry {
		body = withoutFrontmatter(body)
	}

	sum := sha256.Sum256(body)

	return hex.EncodeToString(sum[:])
}

func withoutFrontmatter(body []byte) []byte {
	fence := []byte(frontmatterFence)
	lines := bytes.Split(body, []byte("\n"))

	if !bytes.Equal(lines[0], fence) {
		return body
	}

	for i, line := range lines[1:] {
		if bytes.Equal(line, fence) {
			return bytes.Join(lines[i+2:], []byte("\n"))
		}
	}

	return body
}

func parseCoreDeclaration(content string) ([]coreHashEntry, []finding) {
	var (
		declared []coreHashEntry
		findings []finding
	)

	for i, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		matched := coreLinePattern.FindStringSubmatch(line)

		switch {
		case matched == nil:
			findings = append(findings, finding{
				coreDeclaration, i + 1, coreRule, "`\"パス\" = \"SHA-256 の 16 進（小文字 64 桁）\"` の形ではありません",
			})
		case declaresCore(declared, matched[1]):
			findings = append(findings, finding{coreDeclaration, i + 1, coreRule, matched[1] + " は 2 回目の宣言です"})
		default:
			declared = append(declared, coreHashEntry{file: matched[1], hash: matched[2]})
		}
	}

	if len(declared) == 0 && len(findings) == 0 {
		findings = append(findings, finding{coreDeclaration, 1, coreRule, "共通の本文の宣言が 1 件もありません"})
	}

	return declared, findings
}

func declaresCore(declared []coreHashEntry, file string) bool {
	return slices.ContainsFunc(declared, func(entry coreHashEntry) bool { return entry.file == file })
}

func checkCore(documents []coreDocument, declaration *string) []finding {
	var findings []finding

	if len(documents) == 0 {
		findings = append(findings, finding{
			coreDeclaration, 1, coreRule, "共通の本文が 1 件もありません（" + strings.Join(coreSkills, " / ") + "）",
		})
	}

	if declaration == nil {
		return append(findings, finding{coreDeclaration, 1, coreRule, "共通の本文の宣言がありません"})
	}

	declared, unreadable := parseCoreDeclaration(*declaration)
	if len(unreadable) > 0 {
		return append(findings, unreadable...)
	}

	return slices.Concat(findings, compareCore(documents, declared))
}

func compareCore(documents []coreDocument, declared []coreHashEntry) []finding {
	var findings []finding

	for _, document := range documents {
		actual := coreHash(document.file, document.content)
		at := slices.IndexFunc(declared, func(entry coreHashEntry) bool { return entry.file == document.file })

		switch {
		case at < 0:
			findings = append(findings, finding{document.file, 1, coreRule, fmt.Sprintf(
				"共通の本文なのに %s にありません。固有の文書なら名前を local- で始め、共通なら `\"%s\" = \"%s\"` を足してください",
				coreDeclaration, document.file, actual,
			)})
		case declared[at].hash != actual:
			findings = append(findings, finding{document.file, 1, coreRule, fmt.Sprintf(
				"共通の本文が %s のハッシュと違います。写した本文なら元に戻し、意図した変更ならハッシュを %s に更新してください",
				coreDeclaration, actual,
			)})
		}
	}

	for _, entry := range declared {
		if !slices.ContainsFunc(documents, func(document coreDocument) bool { return document.file == entry.file }) {
			findings = append(findings, finding{coreDeclaration, 1, coreRule, entry.file + " は共通の本文として存在しません"})
		}
	}

	return findings
}

func inspectCore(repo *repository, claude environment) ([]finding, error) {
	var documents []coreDocument

	for _, file := range claude.markdown {
		if !isCoreDocument(file) {
			continue
		}

		content, err := repo.read(file)
		if err != nil {
			return nil, err
		}

		documents = append(documents, coreDocument{file: file, content: []byte(content)})
	}

	declaration, err := repo.readIfPresent(coreDeclaration)
	if err != nil {
		return nil, err
	}

	return checkCore(documents, declaration), nil
}

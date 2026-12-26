package main

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

const (
	translationFile = "SKILL.ja.md"
	translationRule = "translation"
)

var headingPattern = regexp.MustCompile(`^(#{1,6})` + space + `+(` + lineChar + `*?)` + space + `*$`)

type heading struct {
	level  int
	text   string
	number int
}

func (h *heading) String() string {
	if h == nil {
		return "（無し）"
	}

	return fmt.Sprintf("L%d %s %s", h.number, strings.Repeat("#", h.level), h.text)
}

func checkTranslationPair(canonicalFile, canonical string, translation *string) []finding {
	entry := path.Base(canonicalFile)

	if translation == nil {
		return []finding{{canonicalFile, 1, translationRule, "対訳 `" + translationFile + "` がありません"}}
	}

	var findings []finding

	file := path.Join(path.Dir(canonicalFile), translationFile)
	if _, ok := splitFrontmatter(*translation); ok {
		findings = append(findings, finding{
			file, 1, translationRule, "対訳に frontmatter があります（スキルとして読み込まれるのは canonical 側だけです）",
		})
	}

	if !hasTranslationNote(*translation, entry) {
		findings = append(findings, finding{
			file, 1, translationRule, "冒頭に canonical (`" + entry + "`) を指す翻訳注記（引用行）がありません",
		})
	}

	return append(findings, checkHeadingStructure(file, headings(canonical), headings(*translation))...)
}

func checkHeadingStructure(file string, canonical, translation []heading) []finding {
	for i := range max(len(canonical), len(translation)) {
		en, ja := headingAt(canonical, i), headingAt(translation, i)
		if en != nil && ja != nil && en.level == ja.level {
			continue
		}

		line := 1
		if ja != nil {
			line = ja.number
		}

		return []finding{{file, line, translationRule, fmt.Sprintf(
			"見出し構造が canonical とずれています（%d 番目 / canonical %d 見出し・対訳 %d 見出し）\n      canonical: %s\n      対訳:      %s",
			i+1, len(canonical), len(translation), en, ja,
		)}}
	}

	return nil
}

func headingAt(headings []heading, i int) *heading {
	if i >= len(headings) {
		return nil
	}

	return &headings[i]
}

func headings(content string) []heading {
	var found []heading

	for _, line := range linesOutsideFence(content) {
		if matched := headingPattern.FindStringSubmatch(line.text); matched != nil {
			found = append(found, heading{level: len(matched[1]), text: matched[2], number: line.number})
		}
	}

	return found
}

func hasTranslationNote(content, canonical string) bool {
	for line := range strings.SplitSeq(content, "\n") {
		if trimSpace(line) != "" {
			return strings.HasPrefix(line, ">") && strings.Contains(line, canonical)
		}
	}

	return false
}

func isTranslation(file string) bool { return strings.HasSuffix(file, ".ja.md") }

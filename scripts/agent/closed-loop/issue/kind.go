package issue

import (
	"slices"
	"strings"
)

const (
	// KindSkill は、スキルの所見です。
	KindSkill Kind = "skill"
	// KindArchitecture は、構造の所見です。
	KindArchitecture Kind = "architecture"
	// KindDocumentation は、文書の所見です。
	KindDocumentation Kind = "documentation"
	// KindTooling は、道具の所見です。
	KindTooling Kind = "tooling"
	// KindAIMisread は、AI の読み違いの所見です。
	KindAIMisread Kind = "ai-misread"
	// KindCI は、CI の所見です。
	KindCI Kind = "ci"
	// KindDeveloperExperience は、開発の手触りの所見です。
	KindDeveloperExperience Kind = "developer-experience"
)

const kindLabelPrefix = "feedback/"

// Kinds は、分類の全体です。
var Kinds = []Kind{
	KindSkill, KindArchitecture, KindDocumentation, KindTooling, KindAIMisread, KindCI, KindDeveloperExperience,
}

// Kind は、所見の分類です。
type Kind string

// KindsOf は、ラベルの名前から分類を取り出します。知らない分類は落とします。
func KindsOf(labels []string) []Kind {
	kinds := []Kind{}

	for _, label := range labels {
		if name, found := strings.CutPrefix(label, kindLabelPrefix); found && slices.Contains(Kinds, Kind(name)) {
			kinds = append(kinds, Kind(name))
		}
	}

	return kinds
}

// Label は、分類を表すラベルの名前です。
func (k Kind) Label() string {
	return kindLabelPrefix + string(k)
}

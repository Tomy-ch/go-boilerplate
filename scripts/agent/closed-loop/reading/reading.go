// Package reading は、窓の発話から要約の材料を選び、モデルの答えを、公開できる要約に直します。
package reading

import (
	"slices"
	"strings"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"
)

// Summary は、公開できる要約です。
type Summary struct {
	// Sections は、issue.SectionNames の名前から本文への対応です。1 つ以上あります。
	Sections map[string]string
	Kinds    []issue.Kind
	// Dropped は、公開できる形にならずに落とした節の数です。
	Dropped int
}

// Summarize は、events を材料に model へ問い、要約を返します。要約を得られなければ nil と理由を返します。
// clients に無いクライアントの窓と、材料の無い窓では model を呼びません。events の nil は、記録を読めなかったことを
// 表します。
func Summarize(
	observation issue.Observation, events []event.Event, clients []event.Client, model func(prompt string) (string, error),
) (*Summary, issue.SummaryState) {
	if !slices.Contains(clients, event.Client(observation.Client)) {
		return nil, issue.SummaryUnsupported
	}

	if events == nil {
		return nil, issue.SummaryMissing
	}

	candidates := selectMaterial(events, candidateLimit)
	if len(candidates) == 0 {
		return nil, issue.SummaryNoCandidates
	}

	answer, err := model(prompt(observation, candidates))
	if err != nil {
		return nil, issue.SummaryFailed
	}

	sections, kinds := parseAnswer(strings.ToValidUTF8(answer, "\uFFFD"))
	for _, text := range sections {
		if strings.Contains(text, issue.BlockStart) {
			return nil, issue.SummaryFailed
		}
	}

	kept := publishableSections(sections, candidates)
	if len(kept) == 0 {
		return nil, issue.SummaryFailed
	}

	return &Summary{Sections: kept, Kinds: kinds, Dropped: len(sections) - len(kept)}, ""
}

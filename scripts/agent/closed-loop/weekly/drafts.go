package weekly

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/reading"
)

const (
	draftPrefix         = "<!-- closed-loop-draft:"
	draftSourcesPrefix  = "<!-- closed-loop-draft-sources:"
	maxDraftAnswerBytes = 60 * 1024
	maxDraftTitleRunes  = 256
	maxDraftBodyBytes   = 64 * 1024
)

var draftMarker = regexp.MustCompile("^<!-- closed-loop-draft:([0-9a-f]{64}):([1-9][0-9]*):([1-9][0-9]*) -->$")

var (
	errDraftInput       = xerrors.New("統合案の入力に公開用の検査を通らない内容があります")
	errDraftAnswerSize  = xerrors.New("統合案が長すぎます")
	errDraftMismatch    = xerrors.New("作成済みの統合案と今回の計画が一致しません")
	errUnknownSource    = xerrors.New("元 Issue の状態が変わったか、統合案に対象外の番号があります")
	errDraftTitleSize   = xerrors.New("統合案の題名が長すぎます")
	errDraftBodySize    = xerrors.New("統合案の本文が長すぎます")
	errDraftMarker      = xerrors.New("既存の統合案の識別子が不正です")
	errDraftIndex       = xerrors.New("既存の統合案の番号が不正です")
	errDraftMarkerClash = xerrors.New("既存の統合案の識別子が重複または不一致です")
)

// DraftPrompt は、既存の統合案に含まれない Feedback Issue から提案用の入力を組み立てます。
// 対象がなければ空文字列を返します。
func (g GitHub) DraftPrompt(ctx context.Context) (string, error) {
	feedback, integrations, err := g.draftInputs(ctx)
	if err != nil {
		return "", err
	}

	if _, err := existingDrafts(integrations, ""); err != nil {
		return "", err
	}

	targets := draftTargets(feedback, integrations, nil)
	if len(targets) == 0 {
		return "", nil
	}

	prompt := Prompt(targets)
	if reading.LooksSecret(prompt) {
		return "", errDraftInput
	}

	return prompt, nil
}

// PublishDrafts は、提案を現在の Feedback Issue と照合し、元 Issue を開いたまま統合案を起票します。
// 同じ提案を再実行すると作成済みの案を再利用し、起票に失敗した場合はそれまでに確認した Issue 番号も返します。
func (g GitHub) PublishDrafts(ctx context.Context, answer string) ([]int, error) {
	answer = strings.TrimSpace(answer)
	if len(answer) > maxDraftAnswerBytes {
		return nil, errDraftAnswerSize
	}

	batch := fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))

	feedback, integrations, err := g.draftInputs(ctx)
	if err != nil {
		return nil, err
	}

	existing, err := existingDrafts(integrations, batch)
	if err != nil {
		return nil, err
	}

	targets := draftTargets(feedback, integrations, existing)
	concerns, err := ParseConcerns(answer, targets)
	if err != nil {
		return nil, err
	}

	bodies, err := draftBodies(answer, batch, concerns)
	if err != nil {
		return nil, err
	}

	for index, item := range existing {
		if index > len(bodies) || !sameBody(item.Body, bodies[index-1]) {
			return nil, errDraftMismatch
		}
	}

	numbers := make([]int, 0, len(concerns))
	for i, concern := range concerns {
		index := i + 1
		if item, found := existing[index]; found {
			numbers = append(numbers, item.Number)
			continue
		}

		destination := planDestination{Concern: concern}
		number, err := g.create(ctx, destination.title(), bodies[i], concern.Kinds)
		if err != nil {
			return numbers, xerrors.Wrap(err, "統合案を作成できません。同じ起票ジョブを再実行してください")
		}

		numbers = append(numbers, number)
	}

	return numbers, nil
}

func draftBodies(answer, batch string, concerns []Concern) ([]string, error) {
	for i, block := range splitConcerns(answer) {
		if !slices.Equal(unique(block.sources), unique(concerns[i].Sources)) {
			return nil, errUnknownSource
		}
		if utf8.RuneCountInString(concerns[i].Title) > maxDraftTitleRunes {
			return nil, errDraftTitleSize
		}
	}

	var sources []int
	for _, concern := range concerns {
		sources = append(sources, concern.Sources...)
	}
	sources = unique(sources)

	bodies := make([]string, len(concerns))
	for i, concern := range concerns {
		bodies[i] = draftBody(batch, i+1, len(concerns), sources, concern)
		if len(bodies[i]) > maxDraftBodyBytes {
			return nil, errDraftBodySize
		}
	}

	return bodies, nil
}

func (g GitHub) draftInputs(ctx context.Context) ([]Issue, []Issue, error) {
	feedback, err := g.Feedback(ctx)
	if err != nil {
		return nil, nil, err
	}

	integrations, err := g.Integrations(ctx)

	return feedback, integrations, err
}

func draftTargets(feedback, integrations []Issue, existing map[int]Issue) []Source {
	own := make(map[int]bool, len(existing))
	ownSources := map[int]bool{}
	for _, item := range existing {
		own[item.Number] = true
		for _, number := range sourcesIn(item.Body) {
			ownSources[number] = true
		}
	}

	feedback = slices.Clone(feedback)
	for i := range feedback {
		if ownSources[feedback[i].Number] {
			feedback[i].State = "open"
		}
	}

	targets, _ := Sources(feedback)
	others := slices.DeleteFunc(slices.Clone(integrations), func(item Issue) bool { return own[item.Number] })

	return UncoveredSources(targets, others)
}

// UncoveredSources は、既存の統合 Issue が参照または予約していない元 Issue を返します。
func UncoveredSources(targets []Source, integrations []Issue) []Source {
	covered := map[int]bool{}
	for _, item := range integrations {
		for _, source := range integrationSources(item.Body) {
			covered[source] = true
		}
	}

	return slices.DeleteFunc(slices.Clone(targets), func(source Source) bool { return covered[source.Number] })
}

func existingDrafts(integrations []Issue, current string) (map[int]Issue, error) {
	type batchState struct {
		total int
		items map[int]Issue
	}

	batches := map[string]batchState{}
	for _, item := range integrations {
		line, _, _ := strings.Cut(item.Body, "\n")
		if !strings.HasPrefix(line, draftPrefix) {
			continue
		}

		marker := draftMarker.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if marker == nil {
			return nil, errDraftMarker
		}

		index, indexErr := strconv.Atoi(marker[2])
		total, totalErr := strconv.Atoi(marker[3])
		if indexErr != nil || totalErr != nil || index > total {
			return nil, errDraftIndex
		}

		state, found := batches[marker[1]]
		if !found {
			state = batchState{total: total, items: map[int]Issue{}}
			batches[marker[1]] = state
		}

		if _, duplicate := state.items[index]; duplicate || state.total != total {
			return nil, errDraftMarkerClash
		}

		state.items[index] = item
	}

	return batches[current].items, nil
}

func integrationSources(body string) []int {
	return slices.Concat(sourcesIn(body), reservedDraftSources(body))
}

func reservedDraftSources(body string) []int {
	first, rest, _ := strings.Cut(body, "\n")
	if !strings.HasPrefix(first, draftPrefix) {
		return nil
	}

	line, _, _ := strings.Cut(rest, "\n")
	value, ok := strings.CutPrefix(strings.TrimSpace(line), draftSourcesPrefix)
	if !ok || !strings.HasSuffix(value, " -->") {
		return nil
	}

	return numbersIn(strings.TrimSuffix(value, " -->"))
}

func draftBody(batch string, index, total int, sources []int, concern Concern) string {
	concern.Sources = unique(concern.Sources)

	numbers := make([]string, 0, len(sources))
	for _, number := range sources {
		numbers = append(numbers, strconv.Itoa(number))
	}

	return fmt.Sprintf("%s%s:%d:%d -->\n%s%s -->\n\n%s", draftPrefix, batch, index, total,
		draftSourcesPrefix, strings.Join(numbers, ","), integrationBody(concern))
}

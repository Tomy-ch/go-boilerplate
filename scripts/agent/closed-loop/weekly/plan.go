package weekly

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/reading"
	"go-boilerplate/scripts/lib/atomicwrite"
)

const (
	planVersion = 1
	planFile    = "consolidation-v1.json"
	privateFile = 0o600
)

const (
	stagePending    stage = "pending"
	stageCreating   stage = "creating"
	stageCreated    stage = "created"
	stageCommenting stage = "commenting"
	stageCommented  stage = "commented"
	stageClosing    stage = "closing"
	stageClosed     stage = "closed"
)

var (
	errPlanShape      = xerrors.New("統合計画の形式が不正です")
	errPlanSources    = xerrors.New("統合計画と元 Issue の一覧が一致しません")
	errPlanRepository = xerrors.New("統合計画のリポジトリが現在の対象と一致しません")
	errPlanWrite      = xerrors.New("統合計画を保存できません")
)

var (
	destinationStages = []stage{stagePending, stageCreating, stageCreated}
	sourceStages      = []stage{stagePending, stageCommenting, stageCommented, stageClosing, stageClosed}
)

// stage は、書き込みの進み具合です。書き込みの前に進めて保存するので、creating、commenting、closing で
// 止まっていれば、GitHub に届いたかどうかは分かりません。
type stage string

// plan は、保存する統合の計画と進み具合です。
type plan struct {
	Version      int                `json:"version"`
	Repository   string             `json:"repository"`
	Destinations []*planDestination `json:"destinations"`
	Sources      []*planSource      `json:"sources"`
}

// planDestination は、作る統合 Issue です。
type planDestination struct {
	Concern  Concern  `json:"concern"`
	Marker   string   `json:"marker"`
	Progress progress `json:"progress"`
}

type progress struct {
	Stage stage `json:"stage"`
	Issue int   `json:"issue,omitempty"`
}

// planSource は、閉じる元 Issue です。
type planSource struct {
	Issue  int    `json:"issue"`
	Marker string `json:"marker"`
	Stage  stage  `json:"stage"`
}

// newPlan は、concerns をまだ何も書き込んでいない計画にします。
func newPlan(repository string, concerns []Concern, newID func() (uuid.UUID, error)) (*plan, error) {
	p := &plan{Version: planVersion, Repository: repository}

	for _, concern := range concerns {
		marker, err := newID()
		if err != nil {
			return nil, xerrors.Wrap(err, "統合計画の印を作れません")
		}

		concern.Sources = unique(concern.Sources)
		p.Destinations = append(p.Destinations, &planDestination{
			Concern: concern, Marker: marker.String(), Progress: progress{Stage: stagePending},
		})
	}

	for _, number := range p.referenced() {
		marker, err := newID()
		if err != nil {
			return nil, xerrors.Wrap(err, "統合計画の印を作れません")
		}

		p.Sources = append(p.Sources, &planSource{Issue: number, Marker: marker.String(), Stage: stagePending})
	}

	return p, p.validate()
}

// loadPlan は、保存した計画を読みます。計画が無ければ nil です。
func loadPlan(directory, repository string) (*plan, error) {
	content, err := os.ReadFile(filepath.Join(directory, planFile)) //nolint:gosec // 起動した checkout の記録の置き場
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // 計画が無いことは、誤りではなく、これから作る状態
	}

	if err != nil {
		return nil, xerrors.Wrap(err, "統合計画を読めません")
	}

	var p plan
	if err := json.Unmarshal(content, &p); err != nil {
		return nil, xerrors.Wrap(errPlanShape, err.Error())
	}

	if err := p.validate(); err != nil {
		return nil, err
	}

	if !hasBodies(content) {
		return nil, errPlanShape
	}

	if p.Repository != repository {
		return nil, errPlanRepository
	}

	// 保存し直した時に、分類の無い kinds を null でなく [] にする。
	for _, destination := range p.Destinations {
		if destination.Concern.Kinds == nil {
			destination.Concern.Kinds = []issue.Kind{}
		}
	}

	return &p, nil
}

// hasBodies は、計画のすべての関心に説明の欄があるかどうかを返します。空の説明とは区別します。
func hasBodies(content []byte) bool {
	var p struct {
		Destinations []struct {
			Concern struct {
				Body *string `json:"body"`
			} `json:"concern"`
		} `json:"destinations"`
	}

	if err := json.Unmarshal(content, &p); err != nil {
		return false
	}

	for _, destination := range p.Destinations {
		if destination.Concern.Body == nil {
			return false
		}
	}

	return true
}

func (p *plan) save(directory string) error {
	var content bytes.Buffer

	enc := json.NewEncoder(&content)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")

	err := enc.Encode(p)
	if err == nil {
		err = atomicwrite.File(filepath.Join(directory, planFile), content.Bytes(), privateFile)
	}

	if err != nil {
		return xerrors.Join(errPlanWrite, err)
	}

	return nil
}

func (p *plan) validate() error {
	if p.Version != planVersion || p.Repository == "" || len(p.Destinations) == 0 {
		return errPlanShape
	}

	for _, destination := range p.Destinations {
		if destination == nil || !destination.valid() {
			return errPlanShape
		}
	}

	numbers := make([]int, 0, len(p.Sources))

	for _, source := range p.Sources {
		if source == nil || !validMarker(source.Marker) || !slices.Contains(sourceStages, source.Stage) {
			return errPlanShape
		}

		numbers = append(numbers, source.Issue)
	}

	referenced := p.referenced()

	slices.Sort(numbers)
	slices.Sort(referenced)

	if !slices.Equal(numbers, referenced) {
		return errPlanSources
	}

	return nil
}

// referenced は、関心が根拠にした元 Issue の番号を、重ならないように返します。
func (p *plan) referenced() []int {
	var numbers []int
	for _, destination := range p.Destinations {
		numbers = append(numbers, destination.Concern.Sources...)
	}

	return unique(numbers)
}

func (p *plan) complete() bool {
	return !slices.ContainsFunc(p.Destinations, func(d *planDestination) bool { return d.Progress.Stage != stageCreated }) &&
		!slices.ContainsFunc(p.Sources, func(s *planSource) bool { return s.Stage != stageClosed })
}

// destinationsOf は、元 Issue を畳んだ統合 Issue の番号です。まだ作れていない統合 Issue があれば偽です。
func (p *plan) destinationsOf(source int) ([]int, bool) {
	var numbers []int

	for _, destination := range p.Destinations {
		if !slices.Contains(destination.Concern.Sources, source) {
			continue
		}

		if destination.Progress.Stage != stageCreated {
			return nil, false
		}

		numbers = append(numbers, destination.Progress.Issue)
	}

	return numbers, true
}

// publishable は、まだ作っていない統合先の題と説明を、公開できる形に直します。1 つでも公開できなければ、何も変えずに
// 失敗します。作成を送ったものは、届いた文と照合するので変えません。
func (p *plan) publishable() error {
	concerns := make([]Concern, len(p.Destinations))

	var refused []string

	for i, d := range p.Destinations {
		if concerns[i] = d.Concern; d.Progress.Stage != stagePending {
			continue
		}

		concern, reasons := d.Concern.publishable()
		if len(reasons) > 0 {
			refused = append(refused, fmt.Sprintf("統合先 %d (元 Issue %s) %s", i+1, References(concern.Sources), strings.Join(reasons, "、")))
		}

		concerns[i] = concern
	}

	if len(refused) > 0 {
		return xerrors.Wrap(errUnpublishable, strings.Join(refused, " / "))
	}

	for i, d := range p.Destinations {
		d.Concern = concerns[i]
	}

	return nil
}

func (p *plan) status() []string {
	lines := make([]string, 0, len(p.Destinations)+len(p.Sources))

	for i, d := range p.Destinations {
		state := "未作成"

		switch d.Progress.Stage {
		case stageCreated:
			state = fmt.Sprintf("作成済み #%d", d.Progress.Issue)
		case stageCreating:
			state = "作成結果未確定 " + markerLine(d.Marker)
		default:
		}

		lines = append(lines, fmt.Sprintf("  統合先 %d: %s %s (元 Issue %s)", i+1, state, d.title(), References(d.Concern.Sources)))
	}

	for _, s := range p.Sources {
		lines = append(lines, fmt.Sprintf("  元 Issue #%d: %s", s.Issue, p.sourceState(s)))
	}

	return lines
}

func (p *plan) sourceState(s *planSource) string {
	switch s.Stage {
	case stageCommenting:
		return "参照コメントの結果未確定 " + markerLine(s.Marker)
	case stageCommented:
		return "クローズ待ち"
	case stageClosing:
		return "クローズ結果未確定"
	case stageClosed:
		return "クローズ済み"
	default:
	}

	if _, ok := p.destinationsOf(s.Issue); !ok {
		return "統合先待ち"
	}

	return "参照コメント待ち"
}

// title は、表示する題です。公開できる形に直し、直せなければ伏せます。
func (d *planDestination) title() string {
	title, refusal := reading.Publishable(d.Concern.Title)
	if refusal != reading.Accepted {
		return "(題は公開できないので省略)"
	}

	return title
}

func (d *planDestination) valid() bool {
	unknownKind := slices.ContainsFunc(d.Concern.Kinds, func(kind issue.Kind) bool { return !slices.Contains(issue.Kinds, kind) })
	created := d.Progress.Stage == stageCreated

	return d.Concern.Title != "" && len(d.Concern.Sources) > 0 && slices.Min(d.Concern.Sources) > 0 && !unknownKind &&
		validMarker(d.Marker) && slices.Contains(destinationStages, d.Progress.Stage) && created == (d.Progress.Issue > 0)
}

func validMarker(marker string) bool {
	_, err := uuid.Parse(marker)

	return err == nil
}

// markerLine は、計画の印を持つ行です。統合 Issue とコメントの 1 行目に置き、届いたかどうかを後から確かめます。
func markerLine(marker string) string {
	return "<!-- closed-loop-consolidation:" + marker + " -->"
}

func unique(numbers []int) []int {
	var out []int

	for _, number := range numbers {
		if !slices.Contains(out, number) {
			out = append(out, number)
		}
	}

	return out
}

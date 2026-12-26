package weekly

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

const (
	lockFile         = "consolidation.lock"
	privateDirectory = 0o700
)

var (
	errLocked          = xerrors.New("統合ロックを取得できませんでした")
	errNoKind          = xerrors.New("保存済みの計画に分類がありません。" + planFile + " の concern.kinds に足してください")
	errUnpublishable   = xerrors.New("保存済みの計画の文を公開できません。" + planFile + " の concern を直してください")
	errMatches         = xerrors.New("作成結果を一意に確認できません")
	errMismatch        = xerrors.New("保存済みの件名・本文と一致しません")
	errAmbiguous       = xerrors.New("参照コメントを一意に確認できません")
	errClosedElsewhere = xerrors.New("クローズ済みですが参照コメントを確認できません")
	errCommentLost     = xerrors.New("参照コメントを確認できません")
	errCloseLost       = xerrors.New("クローズ結果を確認できません")
)

// Outcome は、統合を進めた結果です。
type Outcome struct {
	Status []string
	// Blocked は、今回進められなかった対象と、その理由です。
	Blocked []string
}

// Consolidator は、directory に計画を保存しながら、Feedback Issue を統合 Issue へ畳みます。
type Consolidator struct {
	directory string
	github    GitHub
}

// NewConsolidator は、directory に計画とロックを置く Consolidator を作ります。
func NewConsolidator(directory string, github GitHub) Consolidator {
	return Consolidator{directory: directory, github: github}
}

// Status は、保存した計画の進み具合と、残っているロックを返します。何も書き込みません。
func (c Consolidator) Status() ([]string, error) {
	p, err := loadPlan(c.directory, c.github.url)
	if err != nil {
		return nil, err
	}

	status := []string{"統合: 保存済みの計画がありません"}
	if p != nil {
		status = append([]string{"統合計画 " + filepath.Join(c.directory, planFile)}, p.status()...)
	}

	lock := filepath.Join(c.directory, lockFile)

	owner, err := os.ReadFile(lock) //nolint:gosec // 起動した checkout の記録の置き場
	if xerrors.Is(err, fs.ErrNotExist) {
		return status, nil
	}

	if err != nil {
		return nil, xerrors.Wrap(err, "統合ロックを読めません")
	}

	pid := strings.TrimSpace(string(owner))
	if pid == "" {
		pid = "不明"
	}

	return append(status, fmt.Sprintf("統合ロック %s (PID %s)", lock, pid)), nil
}

// Run は、保存した計画の続きを進めます。計画が無いか終わっていれば concerns を呼び、関心があれば新しい計画を作ります。
// 個々の統合先や元 Issue を進められなければ Outcome.Blocked に挙げ、計画を保存できないか ctx が終わればエラーを返します。
// 同じ directory で動いている統合があるか、中断した統合のロックが残っていれば失敗します。
func (c Consolidator) Run(ctx context.Context, concerns func() ([]Concern, error)) (Outcome, error) {
	if err := os.MkdirAll(c.directory, privateDirectory); err != nil {
		return Outcome{}, xerrors.Wrap(err, "統合計画の置き場を作れません")
	}

	lock := filepath.Join(c.directory, lockFile)

	f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFile) //nolint:gosec // 起動した checkout の記録の置き場
	if err != nil {
		return Outcome{}, xerrors.Join(xerrors.Wrap(errLocked, lock), err)
	}

	_, err = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	if err := xerrors.Join(err, f.Close()); err != nil {
		return Outcome{}, xerrors.Join(err, os.Remove(lock))
	}

	outcome, err := c.advance(ctx, concerns)

	return outcome, xerrors.Join(err, os.Remove(lock))
}

func (c Consolidator) advance(ctx context.Context, concerns func() ([]Concern, error)) (Outcome, error) {
	p, err := loadPlan(c.directory, c.github.url)
	if err != nil {
		return Outcome{}, err
	}

	if p == nil || p.complete() {
		var outcome Outcome

		p, outcome, err = c.renew(ctx, concerns)
		if err != nil || p == nil {
			return outcome, err
		}
	}

	created, err := c.advanceDestinations(ctx, p)
	if err != nil {
		return Outcome{}, err
	}

	closed, err := c.advanceSources(ctx, p)
	if err != nil {
		return Outcome{}, err
	}

	return Outcome{Status: p.status(), Blocked: slices.Concat(created, closed)}, nil
}

// renew は、新しい計画を作って保存します。進めるものが無ければ、計画は nil で、理由を返します。
func (c Consolidator) renew(ctx context.Context, concerns func() ([]Concern, error)) (*plan, Outcome, error) {
	next, err := concerns()
	if err != nil {
		return nil, Outcome{}, err
	}

	if len(next) == 0 {
		return nil, Outcome{Status: []string{"統合: 新しい統合先がありません"}}, nil
	}

	p, err := newPlan(c.github.url, next, uuid.New)
	if err != nil {
		return nil, Outcome{}, err
	}

	previous, err := c.previous(ctx, p.referenced())
	if err != nil {
		return nil, Outcome{}, err
	}

	if len(previous) > 0 {
		return nil, Outcome{Blocked: []string{"元 Issue を参照する統合先が既にあります: " + References(previous)}}, nil
	}

	if err := p.save(c.directory); err != nil {
		return nil, Outcome{}, err
	}

	return p, Outcome{}, nil
}

// previous は、numbers のどれかを既に根拠にしている統合 Issue の番号を返します。
func (c Consolidator) previous(ctx context.Context, numbers []int) ([]int, error) {
	existing, err := c.github.Integrations(ctx)
	if err != nil {
		return nil, err
	}

	var previous []int

	for _, item := range existing {
		if slices.ContainsFunc(sourcesIn(item.Body), func(n int) bool { return slices.Contains(numbers, n) }) {
			previous = append(previous, item.Number)
		}
	}

	return previous, nil
}

// advanceDestinations は、まだ無い統合 Issue を作り、進めなかった理由を返します。計画を保存できないか ctx が終われば、そこで止めます。
func (c Consolidator) advanceDestinations(ctx context.Context, p *plan) ([]string, error) {
	var (
		blocked  []string
		existing []Issue
	)

	for i, d := range p.Destinations {
		var err error

		switch d.Progress.Stage {
		case stageCreated:
			continue
		case stageCreating:
			if existing == nil {
				existing, err = c.github.Integrations(ctx)
			}

			if err == nil {
				err = c.confirmDestination(p, d, existing)
			}
		default:
			err = c.createDestination(ctx, p, d)
		}

		if err := stopped(ctx, err); err != nil {
			return nil, err
		}

		if err != nil {
			blocked = append(blocked, fmt.Sprintf("統合先 %d を確認できません: %s", i+1, firstLine(err.Error())))
		}
	}

	return blocked, nil
}

func (c Consolidator) createDestination(ctx context.Context, p *plan, d *planDestination) error {
	if len(d.Concern.Kinds) == 0 {
		return errNoKind
	}

	concern, reasons := d.Concern.publishable()
	if len(reasons) > 0 {
		return xerrors.Wrap(errUnpublishable, strings.Join(reasons, "、"))
	}

	// 結果を後から照合できるよう、送る文を、送る前に計画へ残す。
	d.Concern = concern

	if err := c.begin(ctx, p, &d.Progress.Stage, stageCreating); err != nil {
		return err
	}

	number, err := c.github.create(ctx, d.Concern.Title, d.body(), d.Concern.Kinds)
	if err != nil {
		return err
	}

	d.Progress = progress{Stage: stageCreated, Issue: number}

	return p.save(c.directory)
}

// confirmDestination は、届いたか分からない統合 Issue を、existing の中から印で探します。
func (c Consolidator) confirmDestination(p *plan, d *planDestination, existing []Issue) error {
	var matches []Issue

	for _, item := range existing {
		if hasMarker(item.Body, d.Marker) {
			matches = append(matches, item)
		}
	}

	if len(matches) != 1 {
		return xerrors.Wrap(errMatches, fmt.Sprintf("照合 %d 件", len(matches)))
	}

	if matches[0].Title != d.Concern.Title || !sameBody(matches[0].Body, d.body()) {
		return errMismatch
	}

	d.Progress = progress{Stage: stageCreated, Issue: matches[0].Number}

	return p.save(c.directory)
}

// advanceSources は、統合先が揃った元 Issue を閉じ、進めなかった理由を返します。計画を保存できないか ctx が終われば、そこで止めます。
func (c Consolidator) advanceSources(ctx context.Context, p *plan) ([]string, error) {
	var blocked []string

	for _, source := range p.Sources {
		destinations, ready := p.destinationsOf(source.Issue)
		if source.Stage == stageClosed || !ready {
			continue
		}

		err := c.closeSource(ctx, p, source, destinations)
		if err := stopped(ctx, err); err != nil {
			return nil, err
		}

		if err != nil {
			blocked = append(blocked, fmt.Sprintf("元 Issue #%d を確認できません: %s", source.Issue, firstLine(err.Error())))
		}
	}

	return blocked, nil
}

// closeSource は、畳んだ先を示すコメントを確かめてから、元 Issue を閉じます。
func (c Consolidator) closeSource(ctx context.Context, p *plan, source *planSource, destinations []int) error {
	body := markerLine(source.Marker) + "\n" + rollupComment(destinations)

	remote, err := c.github.read(ctx, source.Issue)
	if err != nil {
		return err
	}

	commented, err := findComment(remote.comments, source.Marker, body)

	switch {
	case err != nil:
		return err
	case remote.closed && !commented:
		return errClosedElsewhere
	case remote.closed:
		return c.move(p, source, stageClosed)
	case source.Stage == stageClosing:
		return errCloseLost
	case !commented && source.Stage != stagePending:
		return errCommentLost
	}

	if !commented {
		if err := c.begin(ctx, p, &source.Stage, stageCommenting); err != nil {
			return err
		}

		if err := c.github.comment(ctx, source.Issue, body); err != nil {
			return err
		}
	}

	if err := c.move(p, source, stageCommented); err != nil {
		return err
	}

	if err := c.begin(ctx, p, &source.Stage, stageClosing); err != nil {
		return err
	}

	if err := c.github.close(ctx, source.Issue); err != nil {
		return err
	}

	return c.move(p, source, stageClosed)
}

// stopped は、続きを進めてはならない失敗を返します。中断の後に進めると、送っていない書き込みまで、届いたかどうか
// 分からない状態で計画に残ります。
func stopped(ctx context.Context, err error) error {
	if xerrors.Is(err, errPlanWrite) {
		return err
	}

	return ctx.Err()
}

// begin は、書き込みを送る前に、届いたか分からない段階 sending を保存します。保存の間に ctx が終われば、
// 何も送っていないので、元の段階に戻して失敗します。
func (c Consolidator) begin(ctx context.Context, p *plan, current *stage, sending stage) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	before := *current

	*current = sending
	if err := p.save(c.directory); err != nil {
		return err
	}

	if ctx.Err() == nil {
		return nil
	}

	*current = before
	if err := p.save(c.directory); err != nil {
		return xerrors.Wrap(err, "送る前に中断しましたが、計画を元の段階に戻せません")
	}

	return ctx.Err()
}

func (c Consolidator) move(p *plan, source *planSource, to stage) error {
	source.Stage = to

	return p.save(c.directory)
}

func (d *planDestination) body() string {
	return markerLine(d.Marker) + "\n" + integrationBody(d.Concern)
}

// findComment は、印を持つコメントが、body と同じ内容で 1 つだけあるかどうかを返します。印はあっても
// 内容が違うか、2 つ以上あれば失敗します。
func findComment(comments []string, marker, body string) (bool, error) {
	matches := slices.DeleteFunc(slices.Clone(comments), func(comment string) bool { return !hasMarker(comment, marker) })

	switch {
	case len(matches) == 0:
		return false, nil
	case len(matches) == 1 && sameBody(matches[0], body):
		return true, nil
	default:
		return false, errAmbiguous
	}
}

func hasMarker(body, marker string) bool {
	return strings.TrimSuffix(firstLine(body), "\r") == markerLine(marker)
}

// sameBody は、GitHub が変える改行の形と末尾の空白を除いて比べます。
func sameBody(a, b string) bool {
	normalize := func(body string) string {
		return strings.TrimRightFunc(strings.ReplaceAll(body, "\r\n", "\n"), unicode.IsSpace)
	}

	return normalize(a) == normalize(b)
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")

	return line
}

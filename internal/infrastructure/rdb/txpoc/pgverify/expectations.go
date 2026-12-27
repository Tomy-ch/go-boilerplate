package pgverify

import (
	"go-boilerplate/pkg/xerrors"
)

const (
	trackSQL  = "sql"
	trackCopy = "copy"
	trackBoth = "both"
)

// ErrInvalidExpectations は、期待値の ID、区分、書き方のどれかが定義に反することを示します。
var ErrInvalidExpectations = xerrors.New("invalid expectations")

// Expectations は、実測の前に固定した期待値の全体です。FormConditions は、条件の名前とその内容です。
type Expectations struct {
	BaseCommit     string            `json:"baseCommit"`
	FixedVersions  map[string]string `json:"fixedVersions"`
	FormConditions map[string]string `json:"formConditions"`
	Cases          []Case            `json:"cases"`
}

// Case は、親のケースです。Track は、結果が SQL と COPY のどちらの採否に効くかを表します。
type Case struct {
	ID        string    `json:"id"`
	Criterion int       `json:"criterion"`
	Track     string    `json:"track"`
	SubCases  []SubCase `json:"subCases"`
}

// SubCase は、記録と 1 対 1 で照合する子ケースです。Contract の項目はすべて必須です。
type SubCase struct {
	ID             string         `json:"id"`
	Contract       map[string]any `json:"contract"`
	RequiredEvents []string       `json:"requiredEvents"`
	AbsentEvents   []string       `json:"absentEvents"`
	Forms          Forms          `json:"forms"`
}

// Forms は、処理の書き方の予想と可否です。Allowed の値は採用の条件の名前で、nil は条件が無いことを表します。
type Forms struct {
	Predicted string             `json:"predicted"`
	Allowed   map[string]*string `json:"allowed"`
	Forbidden []string           `json:"forbidden"`
}

// LoadExpectations は、期待値を読んで検証します。数値は桁を落とさずに読みます。
func LoadExpectations(b []byte) (Expectations, error) {
	var exp Expectations
	if err := decodeExact(b, &exp); err != nil {
		return Expectations{}, xerrors.Wrap(err, "failed to parse expectations")
	}
	if len(exp.Cases) == 0 {
		return Expectations{}, xerrors.Wrap(ErrInvalidExpectations, "no cases")
	}
	seen := map[string]bool{}
	for _, c := range exp.Cases {
		if err := exp.validateCase(c, seen); err != nil {
			return Expectations{}, err
		}
	}
	return exp, nil
}

func (e Expectations) validateCase(c Case, seen map[string]bool) error {
	if c.Track != trackSQL && c.Track != trackCopy && c.Track != trackBoth {
		return xerrors.Wrap(ErrInvalidExpectations, "unknown track: "+c.ID)
	}
	if len(c.SubCases) == 0 {
		return xerrors.Wrap(ErrInvalidExpectations, "no sub cases: "+c.ID)
	}
	for _, s := range c.SubCases {
		id := c.ID + "/" + s.ID
		if seen[id] {
			return xerrors.Wrap(ErrInvalidExpectations, "duplicate id: "+id)
		}
		seen[id] = true
		if err := e.validateSubCase(id, s); err != nil {
			return err
		}
	}
	return nil
}

func (e Expectations) validateSubCase(id string, s SubCase) error {
	if !idPattern.MatchString(id) {
		return xerrors.Wrap(ErrInvalidExpectations, "invalid id: "+id)
	}
	if len(s.Contract) == 0 || len(s.Forms.Allowed) == 0 {
		return xerrors.Wrap(ErrInvalidExpectations, "empty contract or forms: "+id)
	}
	for _, condition := range s.Forms.Allowed {
		if condition != nil && e.FormConditions[*condition] == "" {
			return xerrors.Wrap(ErrInvalidExpectations, "undefined condition: "+id)
		}
	}
	return nil
}

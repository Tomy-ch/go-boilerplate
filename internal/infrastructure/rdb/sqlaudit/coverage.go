package sqlaudit

import (
	"slices"

	"go-boilerplate/pkg/xerrors"
)

// P1 の条件の扱いです。
const (
	ConditionCovered  = "covered"
	ConditionPartial  = "partial"
	ConditionChanged  = "changed"
	ConditionExcluded = "excluded"
)

// Condition は、P1 の 1 つの条件を見ている場所です。Audit はケースの ID、Gap は見ていない事や、変わった決定です。
type Condition struct {
	ID     string    `json:"id"`
	Status string    `json:"status"`
	Audit  []string  `json:"audit"`
	Tests  []TestRef `json:"tests"`
	Gap    string    `json:"gap"`
}

// TestRef は、条件を見ている試験の場所です。File はリポジトリの根からのパス、Name は場面の名前です。
type TestRef struct {
	File string `json:"file"`
	Func string `json:"func"`
	Name string `json:"name"`
}

// ExcludedQueries は、監査で流さない query_name と、その理由です。
type ExcludedQueries struct {
	Reason string   `json:"reason"`
	Names  []string `json:"names"`
}

func (s Spec) checkConditions() error {
	claimed := map[[2]string]bool{}
	for _, c := range s.Cases {
		for _, id := range c.P1 {
			claimed[[2]string{id, c.ID}] = true
		}
	}
	seen := map[string]bool{}
	for _, c := range s.P1 {
		if seen[c.ID] || !c.explained() {
			return xerrors.Wrap(ErrInvalidSpec, "duplicated or unexplained condition "+c.ID)
		}
		seen[c.ID] = true
		for _, caseID := range c.Audit {
			pair := [2]string{c.ID, caseID}
			if !claimed[pair] {
				return xerrors.Wrap(ErrInvalidSpec, "case does not claim condition "+c.ID)
			}
			delete(claimed, pair)
		}
	}
	if len(claimed) > 0 {
		return xerrors.Wrap(ErrInvalidSpec, "case claims a condition the table does not list")
	}
	return nil
}

func (s Spec) checkQueryNames() error {
	taken := map[string]bool{}
	for _, name := range s.observedQueryNames() {
		taken[name] = true
	}
	for _, e := range s.ExcludedQueries {
		if e.Reason == "" {
			return xerrors.Wrap(ErrInvalidSpec, "query names excluded without a reason")
		}
		for _, name := range e.Names {
			if name == "" || taken[name] {
				return xerrors.Wrap(ErrInvalidSpec, "excluded query name is empty, repeated or observed: "+name)
			}
			taken[name] = true
		}
	}
	return nil
}

func (s Spec) observedQueryNames() []string {
	var names []string
	for _, c := range s.Cases {
		for _, sub := range c.SubCases {
			for _, op := range sub.Ops {
				if op.QueryName != "" {
					names = append(names, op.QueryName)
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (c Condition) explained() bool {
	seen := len(c.Audit)+len(c.Tests) > 0
	switch c.Status {
	case ConditionCovered:
		return seen && c.Gap == ""
	case ConditionPartial, ConditionChanged:
		return seen && c.Gap != ""
	case ConditionExcluded:
		return !seen && c.Gap != ""
	default:
		return false
	}
}

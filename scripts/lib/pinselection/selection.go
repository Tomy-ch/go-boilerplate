// Package pinselection は pin 更新の対象と承認済み解決先を検証します。
package pinselection

import (
	"fmt"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

var (
	// ErrAllowFresh は早期採用の指定が対象または解決先と一致しない場合のエラーです。
	ErrAllowFresh = xerrors.New("早期採用の指定が対象または解決先と一致しません")
	// ErrOnly は選択対象または承認値が現在の参照と一致しない場合のエラーです。
	ErrOnly = xerrors.New("解決対象の指定が現在の参照と一致しません")
)

// Selection は更新対象、早期採用値、承認済みの解決先を保持します。
// Expected が nil のとき、選択対象の承認値は指定されていません。
type Selection struct {
	Approved map[string]string
	Only     map[string]bool
	Expected map[string]string
}

// New は承認値の有無を保ったまま選択条件を組み立てます。
func New(approved map[string]string, only map[string]bool, expected ...map[string]string) Selection {
	selection := Selection{Approved: approved, Only: only}
	if len(expected) > 0 {
		selection.Expected = expected[0]
	}
	return selection
}

// Parse はカンマ区切りの指定を解釈し、値を valid で検証します。
// 不正な早期採用値には ErrAllowFresh、対象・承認値には ErrOnly を返します。
func Parse(rawAllow, rawOnly, rawExpect string, valid func(string) bool) (Selection, error) {
	approved, err := parsePins(rawAllow, valid, ErrAllowFresh)
	if err != nil {
		return Selection{}, err
	}
	only, err := ParseOnly(rawOnly)
	if err != nil {
		return Selection{}, err
	}
	expected, err := parsePins(rawExpect, valid, ErrOnly)
	if err != nil {
		return Selection{}, err
	}
	return Selection{Approved: approved, Only: only, Expected: expected}, nil
}

func parsePins(raw string, valid func(string) bool, invalid error) (map[string]string, error) {
	pins := map[string]string{}
	if raw == "" {
		return pins, nil
	}
	for item := range strings.SplitSeq(raw, ",") {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" || !valid(value) {
			return nil, xerrors.Wrap(invalid, item)
		}
		if _, duplicate := pins[key]; duplicate {
			return nil, xerrors.Wrap(invalid, "重複: "+key)
		}
		pins[key] = value
	}
	return pins, nil
}

// ParseOnly はカンマ区切りの対象キーを解釈し、空または重複したキーを拒否します。
func ParseOnly(raw string) (map[string]bool, error) {
	only := map[string]bool{}
	if raw == "" {
		return only, nil
	}
	for key := range strings.SplitSeq(raw, ",") {
		if key == "" || only[key] {
			return nil, xerrors.Wrap(ErrOnly, key)
		}
		only[key] = true
	}
	return only, nil
}

// Validate は対象キーと承認値が keys に含まれ、互いに矛盾しないことを確認します。
func (s Selection) Validate(keys map[string]bool) error {
	if len(s.Only) > 0 && s.Expected == nil {
		return xerrors.Wrap(ErrOnly, "選択対象の承認値がありません")
	}
	if err := s.validateTargets(keys); err != nil {
		return err
	}
	return s.validateExpected()
}

func (s Selection) validateTargets(keys map[string]bool) error {
	for key := range s.Approved {
		if !keys[key] {
			return xerrors.Wrap(ErrAllowFresh, "対象外: "+key)
		}
		if len(s.Only) > 0 && !s.Only[key] {
			return xerrors.Wrap(ErrAllowFresh, "解決対象外: "+key)
		}
	}
	for key := range s.Only {
		if !keys[key] {
			return xerrors.Wrap(ErrOnly, "対象外: "+key)
		}
	}
	return nil
}

func (s Selection) validateExpected() error {
	for key, value := range s.Expected {
		if !s.Only[key] {
			return xerrors.Wrap(ErrOnly, "承認対象外: "+key)
		}
		if fresh, ok := s.Approved[key]; ok && fresh != value {
			return xerrors.Wrap(ErrAllowFresh, "承認値不一致: "+key)
		}
	}
	for key := range s.Only {
		if _, ok := s.Expected[key]; !ok {
			return xerrors.Wrap(ErrOnly, "承認値無し: "+key)
		}
	}
	return nil
}

// ValidateKeys は keys に含まれるキーについて選択条件を検証します。
func ValidateKeys[T any](selection Selection, keys map[string]T) error {
	keySet := make(map[string]bool, len(keys))
	for key := range keys {
		keySet[key] = true
	}
	return selection.Validate(keySet)
}

// RetainUnselected は選択外のキーについて既存の pin を lock に引き継ぎます。
// 引き継いだ場合は true を返し、既存の pin がなければ ErrOnly を返します。
func (s Selection) RetainUnselected(key string, existing, lock map[string]string) (bool, error) {
	if len(s.Only) == 0 || s.Only[key] {
		return false, nil
	}
	previous, ok := existing[key]
	if !ok {
		return false, xerrors.Wrap(ErrOnly, "既存ピン無し: "+key)
	}
	lock[key] = previous
	return true, nil
}

// Candidate は解決先を承認値と照合し、適用する最小経過日数を返します。
// 早期採用が承認済みなら 0 日を返します。
func (s Selection) Candidate(key, value string, minAgeDays int) (int, error) {
	if len(s.Only) > 0 {
		if want := s.Expected[key]; want != value {
			return 0, xerrors.Wrap(ErrOnly, fmt.Sprintf("%s: 承認 %s、現在 %s", key, want, value))
		}
	}
	if want, ok := s.Approved[key]; ok && want != value {
		return 0, xerrors.Wrap(ErrAllowFresh, fmt.Sprintf("%s: 承認 %s、現在 %s", key, want, value))
	}
	if _, ok := s.Approved[key]; ok {
		return 0, nil
	}
	return minAgeDays, nil
}

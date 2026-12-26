package main

import (
	"encoding/json"
	"fmt"
	"slices"

	"go-boilerplate/pkg/xerrors"
)

const statusCheckRule = "required_status_checks"

var errRulesetShape = xerrors.New("ruleset の形が違います")

// object は JSON のオブジェクト。構造体へ読み込むと、encoding/json がキーの大文字と小文字を区別しない。
type object map[string]json.RawMessage

// decode は key の値を out へ読み込む。値が無いか null ならエラーを返す。
func (o object) decode(key string, out any) error {
	raw, ok := o[key]
	if !ok || string(raw) == "null" {
		return xerrors.Wrap(errRulesetShape, key+" がありません")
	}

	return xerrors.Wrap(json.Unmarshal(raw, out), "parse "+key)
}

// parseContexts は、ruleset の一覧が必須とする検査の名前を、重複を除いて返す。
func parseContexts(body []byte) ([]string, error) {
	var rulesets []object
	if err := json.Unmarshal(body, &rulesets); err != nil {
		return nil, xerrors.Wrap(err, "parse")
	}

	var contexts []string
	for i, set := range rulesets {
		var rules []object
		if err := set.decode("rules", &rules); err != nil {
			return nil, xerrors.Wrap(err, fmt.Sprintf("[%d]", i))
		}
		for j, r := range rules {
			names, err := contextsOf(r)
			if err != nil {
				return nil, xerrors.Wrap(err, fmt.Sprintf("[%d].rules[%d]", i, j))
			}
			contexts = append(contexts, names...)
		}
	}
	slices.Sort(contexts)

	return slices.Compact(contexts), nil
}

// contextsOf は、r が必須とする検査の名前を返す。検査を必須にするルールでなければ空を返す。
func contextsOf(r object) ([]string, error) {
	var kind string
	if err := r.decode("type", &kind); err != nil {
		return nil, err
	}
	if kind != statusCheckRule {
		return nil, nil
	}

	var parameters object
	if err := r.decode("parameters", &parameters); err != nil {
		return nil, err
	}
	var checks []object
	if err := parameters.decode(statusCheckRule, &checks); err != nil {
		return nil, err
	}

	names := make([]string, 0, len(checks))
	for _, check := range checks {
		var name string
		if err := check.decode("context", &name); err != nil {
			return nil, err
		}
		if name == "" {
			return nil, xerrors.Wrap(errRulesetShape, "context が空です")
		}
		names = append(names, name)
	}

	return names, nil
}

// Package main は、ruleset が必須とする検査を報告する job が 1 件だけあり、その workflow が
// pull request で必ず起動するかを検査する。
package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const (
	toolName        = "required-check-lint"
	rulesetFile     = ".github/settings/branch-protection.json"
	statusCheckRule = "required_status_checks"
)

var (
	errNoRules  = xerrors.New("rules の無い ruleset があります")
	errNoChecks = xerrors.New(rulesetFile + " の required status check が 0 件です（必須の検査を置かないなら、" +
		"この検査を呼ぶ make のターゲットから外してください）")
)

type ruleset struct {
	Rules []rule `json:"rules"`
}

type rule struct {
	Type       string         `json:"type"`
	Parameters ruleParameters `json:"parameters"`
}

type ruleParameters struct {
	RequiredStatusChecks []statusCheck `json:"required_status_checks"` //nolint:tagliatelle // GitHub API の名前
}

type statusCheck struct {
	Context string `json:"context"`
}

func main() {
	os.Exit(lintreport.Finish(os.Stderr, "✘ "+toolName+": ", run(".", os.Stdout, os.Stderr)))
}

// run は root 配下の ruleset と workflow を照合し、違反があれば報告して lintreport.ErrViolation を返す。
func run(root string, stdout, stderr io.Writer) error {
	contexts, err := loadContexts(root)
	if err != nil {
		return err
	}

	files, err := workflow.Load(root)
	if err != nil {
		return err
	}

	if findings := checkRequiredChecks(contexts, files); len(findings) > 0 {
		if err := lintreport.Printf(
			stderr, "✘ %s: %d 件の不整合\n\n%s\n", toolName, len(findings), lintreport.Format(findings),
		); err != nil {
			return err
		}

		return lintreport.ErrViolation
	}

	return lintreport.Printf(
		stdout, "✓ %s: %d required contexts の報告 job と起動条件すべて OK\n", toolName, len(contexts),
	)
}

// loadContexts は、root 配下の ruleset が必須とする検査の名前を、重複を除いて返す。
// 1 件も無ければ errNoChecks を返す。
func loadContexts(root string) ([]string, error) {
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rulesetFile))) //nolint:gosec // G304: 固定のパスのみ
	if err != nil {
		return nil, xerrors.Wrap(err, "read "+rulesetFile)
	}

	var rulesets []ruleset
	if err := json.Unmarshal(body, &rulesets); err != nil {
		return nil, xerrors.Wrap(err, "parse "+rulesetFile)
	}

	var contexts []string
	for _, set := range rulesets {
		if set.Rules == nil {
			return nil, xerrors.Wrap(errNoRules, rulesetFile)
		}
		for _, r := range set.Rules {
			if r.Type != statusCheckRule {
				continue
			}
			for _, check := range r.Parameters.RequiredStatusChecks {
				if !slices.Contains(contexts, check.Context) {
					contexts = append(contexts, check.Context)
				}
			}
		}
	}

	if len(contexts) == 0 {
		return nil, errNoChecks
	}

	return contexts, nil
}

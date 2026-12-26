// Package main は、setup-mise が固定する mise の版、digest、キャッシュのキーが揃っているかを検査する。
//
// キーが古い版や digest のままだと、上げたはずの mise の代わりに、前のキャッシュが使われる。
package main

import (
	"io"
	"os"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const actionFile = ".github/actions/setup-mise/action.yaml"

var errUnreadable = xerrors.New(actionFile + " を読めません（リポジトリルートで実行してください）")

func main() {
	os.Exit(lintreport.Finish(os.Stderr, "❌ ", run(".", os.Stdout, os.Stderr)))
}

// run は root 配下の setup-mise を検査し、違反があれば報告して lintreport.ErrViolation を返す。
func run(root string, stdout, stderr io.Writer) error {
	source, err := workflow.ReadFile(root, actionFile)
	if err != nil {
		return xerrors.Join(errUnreadable, err)
	}
	steps, err := workflow.ParseAction(actionFile, string(source))
	if err != nil {
		return err
	}

	pin, err := readPin(steps)
	if err != nil {
		return xerrors.Wrap(err, actionFile)
	}

	if violations := findViolations(pin); len(violations) > 0 {
		if err := lintreport.Printf(
			stderr,
			"❌ %s の版 / digest / キャッシュキーが揃っていません\n   %s\n",
			actionFile, strings.Join(violations, "\n   "),
		); err != nil {
			return err
		}

		return lintreport.ErrViolation
	}

	return lintreport.Printf(stdout, "✅ mise の版 / digest / キャッシュキーが揃っています\n")
}

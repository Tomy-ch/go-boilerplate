// Package main は、workflow が自分で組む Markdown のフェンスと inline code span を検査する。
//
// 見るのは次の 3 点。決まりの理由は .github/workflows/README.md の PR comment fencing が持つ。
//
//  1. `run:` が固定長のフェンスを出力していないこと
//  2. 複数の workflow が持つ `fence_for` の実装が、互いに一致していること
//  3. 本文をそのまま渡す呼び出しを持つ workflow が、inline code span へ値を埋め込んでいないこと
//
// 2 の複製は、1 つのシェルのファイルへまとめない。actionlint は workflow だけを、actions-shellcheck は
// composite action だけを読むので、まとめた先はどちらの検査からも外れる。
//
// 3 はファイル単位で見る。どのステップが作った本文かは追わないので、余分に見つけることがあり、除外の
// 一覧で受ける。変数や jq の連結で組んだ span は見つけられない。
//
// 1 が見るのは `echo` と `printf` の行だけで、ヒアドキュメントや変数に入れたフェンスは見つけられない。
package main

import (
	"io"
	"os"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const toolName = "pr-comment-fence-lint"

// passThroughExclusions は、解決するまで span の検査から外す workflow。空が正常な状態。
var passThroughExclusions []exclusion

func main() {
	os.Exit(lintreport.Finish(
		os.Stderr, "✗ "+toolName+": ", run(".", passThroughExclusions, os.Stdout, os.Stderr),
	))
}

// run は root 配下の workflow をすべて検査し、違反があれば報告して lintreport.ErrViolation を返す。
func run(root string, exclusions []exclusion, stdout, stderr io.Writer) error {
	files, err := workflow.Load(root)
	if err != nil {
		return err
	}

	var (
		violations      []string
		implementations []implementation
	)
	for _, file := range files {
		violations = append(violations, scanWorkflow(file, exclusions)...)
		for _, script := range scriptsOf(file) {
			bodies, err := extractFenceFors(script)
			if err != nil {
				return xerrors.Wrap(err, file.Path)
			}
			for _, body := range bodies {
				implementations = append(implementations, implementation{file: file.Path, body: body})
			}
		}
	}
	violations = append(violations, compareImplementations(implementations)...)

	if n := len(violations); n > 0 {
		if err := lintreport.Printf(
			stderr, "✗ %s\n\n✗ %s: %d 件の違反があります\n", strings.Join(violations, "\n✗ "), toolName, n,
		); err != nil {
			return err
		}

		return lintreport.ErrViolation
	}

	for _, e := range exclusions {
		if err := lintreport.Printf(stdout, "- span 検査を除外: %s — %s\n", e.name, e.reason); err != nil {
			return err
		}
	}

	return lintreport.Printf(
		stdout,
		"✓ %s: %d ワークフロー / fence_for 実装 %d 件すべて OK\n",
		toolName, len(files), len(implementations),
	)
}

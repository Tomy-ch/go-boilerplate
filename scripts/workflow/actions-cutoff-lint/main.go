// Package main は、ジョブが打ち切られたときの振る舞いが workflow に書かれているかを検査する。
//
// 見るのは `timeout-minutes` と、PR コメントを投稿するステップの `if:` と `title:` の 3 点。
// 決まりの理由は .github/workflows/README.md の Job Cut-off が持つ。
//
// 静的に読めるものだけを見る。`!always()` のように到達を打ち消す式は見つけられない。
package main

import (
	"io"
	"os"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const toolName = "actions-cutoff-lint"

var errNoCommentSteps = xerrors.New(
	workflow.CommentAction + " を呼ぶステップが 0 件です（検査が的を外しています。" +
		"アクションを移したなら scripts/lib/workflow の CommentAction を直し、" +
		"使うのをやめたなら、この検査を呼ぶ make のターゲットから外してください）",
)

func main() {
	os.Exit(lintreport.Finish(os.Stderr, "✘ "+toolName+": ", run(".", os.Stdout, os.Stderr)))
}

// run は root 配下の workflow をすべて検査し、違反があれば報告して lintreport.ErrViolation を返す。
func run(root string, stdout, stderr io.Writer) error {
	files, err := workflow.Load(root)
	if err != nil {
		return err
	}

	var total scan
	for _, file := range files {
		result, err := scanWorkflow(file)
		if err != nil {
			return xerrors.Wrap(err, file.Path)
		}
		total.findings = append(total.findings, result.findings...)
		total.jobs += result.jobs
		total.steps += result.steps
	}

	// 規約が守られていれば必ず 1 件以上になる。0 件は、アクションの移動や書式の変化で照合が外れた状態。
	if total.steps == 0 {
		return errNoCommentSteps
	}

	if n := len(total.findings); n > 0 {
		if err := lintreport.Printf(
			stderr,
			"✘ %s: %d 件の違反\n\n%s\n\n検査 %d ワークフロー / %d ジョブ / %d コメントステップ中 %d 件 NG\n",
			toolName, n, lintreport.Format(total.findings), len(files), total.jobs, total.steps, n,
		); err != nil {
			return err
		}

		return lintreport.ErrViolation
	}

	return lintreport.Printf(
		stdout,
		"✓ %s: %d ワークフロー / %d ジョブ / %d コメントステップすべて OK\n",
		toolName, len(files), total.jobs, total.steps,
	)
}

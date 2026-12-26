// Package main は、PR コメントを投稿するジョブに secret が渡っていないかを検査する。
//
// マスキングを当てにできない理由と、GITHUB_TOKEN だけを許す根拠は、.github/workflows/README.md の
// 「A job that comments on a PR is passed no secret」が持つ。
package main

import (
	"io"
	"os"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
	"go-boilerplate/scripts/lib/workflow"
)

const toolName = "pr-comment-secret-lint"

var errNoCommentingJobs = xerrors.New(
	workflow.CommentAction + " を使うジョブが 0 件です（検査が的を外しています。" +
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
	}

	if total.jobs == 0 {
		return errNoCommentingJobs
	}

	if n := len(total.findings); n > 0 {
		if err := lintreport.Printf(
			stderr,
			"✘ %s: %d 件の違反\n\n%s\n\n検査 %d ワークフロー / %d ジョブ中 %d 件 NG\n",
			toolName, n, lintreport.Format(total.findings), len(files), total.jobs, n,
		); err != nil {
			return err
		}

		return lintreport.ErrViolation
	}

	return lintreport.Printf(
		stdout, "✓ %s: %d ワークフロー / %d ジョブすべて OK\n", toolName, len(files), total.jobs,
	)
}

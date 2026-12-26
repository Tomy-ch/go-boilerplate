// Package main は、PR が Markdown の書式検査の入力を変えていないときに、検査を省けると知らせるツール。
//
// 省けると確かめられたときだけ標準出力へ skip と書く。確かめられないときは、何も書かずに成功する。
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"go-boilerplate/pkg/exec"
)

var formatInputs = []string{
	":(glob)**/*.md",
	":(glob).markdownlint*",
	":(glob)scripts/lib/**",
	":(glob)scripts/lint/mermaid-lint/**",
	":(glob)scripts/lint/markdown-format-needed/**",
	"scripts/package.json",
	"scripts/pnpm-lock.yaml",
	"scripts/pnpm-workspace.yaml",
	"scripts/tsconfig.json",
	".makefiles/markdown/lint.mk",
	"makefile",
	"mise.toml",
	"mise.tool.toml",
	".github/workflows/md-lint.yaml",
	".github/workflows/doc-references.yaml",
	":(glob).github/actions/setup-mise/**",
}

func main() {
	log.SetFlags(0)

	if err := run(context.Background(), exec.OS{}, os.Args[1:], os.Stdout); err != nil {
		log.Fatalf("✘ markdown-format-needed: %v", err)
	}
}

func run(ctx context.Context, git exec.Runner, args []string, stdout io.Writer) error {
	if len(args) != 1 || !isMergeOf(ctx, git, args[0]) || !inputsUnchanged(ctx, git) {
		return nil
	}

	_, err := fmt.Fprintln(stdout, "skip")

	return err
}

func isMergeOf(ctx context.Context, git exec.Runner, head string) bool {
	merged, err := git.Output(ctx, "", nil, "git", []string{"rev-parse", "--verify", "--quiet", "HEAD^2"})

	return err == nil && head != "" && strings.TrimSpace(string(merged)) == head
}

func inputsUnchanged(ctx context.Context, git exec.Runner) bool {
	args := []string{"diff", "--quiet", "--no-ext-diff", "--no-renames", "HEAD^1", "HEAD", "--"}
	_, err := git.Output(ctx, "", nil, "git", append(args, formatInputs...))

	return err == nil
}

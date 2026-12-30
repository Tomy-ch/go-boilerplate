// Package main は、上流のボイラープレートである間だけ成り立つ記述を落とし、終わったら自分を消す。
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markertree"
	"go-boilerplate/scripts/setup/lib/workflowdecl"
)

const (
	marker    = "boilerplate-only"
	setupDir  = "scripts/setup"
	toolName  = "remove-boilerplate-identity"
	selfDir   = setupDir + "/" + toolName
	sharedDir = "lib"
)

var (
	// 生成物は、印を落としても作り直すと戻る。
	excludedPaths = []string{
		"docs/portal/guides",
		"docs/coverage",
		"docs/db-schema",
		"docs/godoc",
		"graphify-out",
		"tmp",
	}

	// 全体が上流だけのもの。印で囲まずに丸ごと消す。
	deletedPaths = []string{
		"docs/get-started/boilerplate-only-conventions.md",
		"docs/get-started/boilerplate-only-conventions.ja.md", // doc-pair:line
		"docs/plan",
		"scripts/lint/premise-lint",
		"scripts/lint/marker-baseline",
		// 初期化の道具を走らせる CI。verify-setup も同じパスを消す。
		".github/workflows/setup-scripts-check.yaml",
	}
)

type removal struct {
	stripped   []markertree.File
	deleted    []string
	undeclared []string
}

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New(toolName, stderr)
	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	report, err := remove(root, *dryRun)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

// remove は、書く前に全部を下見する。途中で失敗すると、make の入口だけが先に消えて走らせ直せなくなる。
func remove(root string, dryRun bool) (string, error) {
	planned, err := apply(root, true)
	if err != nil {
		return "", err
	}

	if len(planned.stripped)+len(planned.deleted)+len(planned.undeclared) == 0 {
		return "除去対象は見つかりませんでした。\n", nil
	}

	shared, err := unusedSharedPaths(root)
	if err != nil {
		return "", err
	}

	planned.deleted = append(planned.deleted, shared...)

	if dryRun {
		return describe(planned, true), nil
	}

	done, err := apply(root, false)
	if err != nil {
		return "", err
	}

	if _, err := files.Remove(root, append([]string{selfDir}, shared...), false); err != nil {
		return "", err
	}

	done.deleted = append(done.deleted, shared...)

	return describe(done, false), nil
}

// unusedSharedPaths は、使う道具がほかに残らないときだけ、共有の部品のパスを返す。
func unusedSharedPaths(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(setupDir)))
	if err != nil {
		return nil, xerrors.Wrap(err, setupDir+" を読めません")
	}

	survives := slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return entry.IsDir() && entry.Name() != sharedDir && entry.Name() != toolName
	})
	if survives {
		return nil, nil
	}

	return files.Remove(root, []string{setupDir + "/" + sharedDir}, true)
}

func apply(root string, dryRun bool) (removal, error) {
	stripped, err := stripFiles(root, dryRun)
	if err != nil {
		return removal{}, err
	}

	deleted, err := files.Remove(root, deletedPaths, dryRun)
	if err != nil {
		return removal{}, err
	}

	undeclared, err := workflowdecl.Drop(root, deletedPaths, dryRun)
	if err != nil {
		return removal{}, err
	}

	return removal{stripped: stripped, deleted: deleted, undeclared: undeclared}, nil
}

func stripFiles(root string, dryRun bool) ([]markertree.File, error) {
	return markertree.Strip(root, marker, isScanTarget, dryRun)
}

// isScanTarget は、rel の印を落とすかを返す。丸ごと消すものは、印の形をテストの入力に持つことがあるので読まない。
// 拡張子や名前では絞らない。絞ると、書いた印が何も出力されずに残る。
func isScanTarget(rel string) bool {
	return !slices.ContainsFunc(slices.Concat(excludedPaths, deletedPaths, []string{selfDir}), func(excluded string) bool {
		return rel == excluded || strings.HasPrefix(rel, excluded+"/")
	})
}

func describe(result removal, dryRun bool) string {
	var report strings.Builder

	report.WriteString("🧹 ボイラープレート限定の記述を除去します。\n")

	labels := []string{"除去完了", "削除完了", "宣言の除去完了"}
	ending := "✅ 除去が完了し、このツールも撤去しました。"

	if dryRun {
		report.WriteString("   モード: dry-run（ファイルは変更しません）\n")

		labels = []string{"【Dry Run】除去対象", "【Dry Run】削除対象", "【Dry Run】宣言の除去対象"}
		ending = "次の手順: DRY_RUN を外して再実行"
	}

	lines := make([]string, 0, len(result.stripped))
	for _, item := range result.stripped {
		lines = append(lines, fmt.Sprintf("%s (%d 行)", item.Path, item.Removed))
	}

	for i, items := range [][]string{lines, result.deleted, result.undeclared} {
		fmt.Fprintf(&report, "\n%s: %d 件\n", labels[i], len(items))

		for _, item := range items {
			report.WriteString("  - " + item + "\n")
		}
	}

	report.WriteString("\n" + ending + "\n")

	return report.String()
}

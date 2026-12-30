// Package main は、サンプル API を撤去する。宣言したパスを消し、残るファイルから印の区間を落とす。
package main

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/workflowdecl"
)

const toolName = "remove-sample-api"

func main() {
	tool := func(root string, args []string, stdout, stderr io.Writer) error {
		return run(context.Background(), root, args, stdout, stderr)
	}

	os.Exit(cliargs.Main(tool, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New(toolName, stderr)
	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	var report strings.Builder

	failure := remove(ctx, root, *dryRun, &report)
	_, err := io.WriteString(stdout, report.String())

	if failure != nil {
		return failure
	}

	return xerrors.Wrap(err, "結果を書き出せません")
}

func remove(ctx context.Context, root string, dryRun bool, report *strings.Builder) error {
	report.WriteString(describeStart(root, dryRun))

	if _, err := unusedSharedPaths(root); err != nil {
		return err
	}

	hasBaseline, err := baselineExists(root)
	if err != nil {
		return err
	}

	// 止まる理由は、書き始める前に見つける。
	planned, err := apply(root, true)
	if err != nil {
		return err
	}

	before, err := gitcommit.ReadState(ctx, root)
	if err != nil {
		return xerrors.Wrap(err, "撤去の前の Git の状態を読めません")
	}

	if dryRun {
		report.WriteString(describeRemoval(planned, true) + describeDryRunEnd())

		return nil
	}

	result, err := apply(root, false)
	if err != nil {
		report.WriteString(describeRenumbered("番号を詰める予定だったファイル", planned.renumbered))

		return xerrors.Wrap(err, restoreHint)
	}

	result.before = before
	report.WriteString(describeRemoval(result, false))

	return xerrors.Wrap(finish(root, hasBaseline, result, report), restoreHint)
}

func apply(root string, dryRun bool) (removal, error) {
	stripped, err := stripFiles(root, dryRun)
	if err != nil {
		return removal{}, err
	}

	// 印を落とすと中身が変わるので、ハッシュはその後に取る。
	renumbered, err := planRenumbering(root)
	if err != nil {
		return removal{}, err
	}

	undeclared, err := workflowdecl.Drop(root, registeredPaths(), dryRun)
	if err != nil {
		return removal{}, err
	}

	deleted, err := files.Remove(root, registeredPaths(), dryRun)
	if err != nil {
		return removal{}, err
	}

	if !dryRun {
		if err := renumber(root, renumbered); err != nil {
			return removal{}, err
		}
	}

	return removal{deleted: deleted, stripped: stripped, undeclared: undeclared, renumbered: renumbered}, nil
}

// finish は、撤去した後の木に合わせて記録を書き、空になった置き場と、使う道具の無くなった部品を片付ける。
func finish(root string, hasBaseline bool, result removal, report *strings.Builder) error {
	shared, err := unusedSharedPaths(root)
	if err != nil {
		return err
	}

	record := snapshot{
		RegisteredPaths: append(registeredPaths(), shared...),
		Residues:        residueWords(),
		Renumbered:      result.renumbered,
		BaseCommit:      result.before.Commit,
		MissingBefore:   result.before.Missing,
		AddedBefore:     result.before.Added,
	}
	if err := writeSnapshot(root, record); err != nil {
		return err
	}

	report.WriteString(describeEmptied(removeEmptyDirectories(root, result.deleted)))

	removed, err := files.Remove(root, shared, false)
	if err != nil {
		return err
	}

	report.WriteString(describeShared(removed))

	if hasBaseline {
		if err := rewriteBaseline(root); err != nil {
			return err
		}

		report.WriteString("🧹 マーカー行のベースラインを撤去後のツリーで引き直しました。\n")
	}

	report.WriteString(describeEnd())

	return nil
}

func baselineExists(root string) (bool, error) {
	name := filepath.Join(root, filepath.FromSlash(markerbaseline.File))

	_, err := markerbaseline.Read(name)
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return true, files.EnsureWritable(name)
}

func rewriteBaseline(root string) error {
	counted, err := markerbaseline.Scan(root)
	if err != nil {
		return err
	}

	return markerbaseline.Write(filepath.Join(root, filepath.FromSlash(markerbaseline.File)), counted)
}

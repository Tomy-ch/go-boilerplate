// Package main は、ドキュメントとスキルの対訳を、選んだ言語で解決してコミットするツール。
//
//	remove-doc-language --lang en|ja|both [--dry-run]
//
// en は対訳を消し、ja は対訳を正本の名前に変える。both はどちらも残し、選択のための印だけを落とす。
// dry-run では、書き込みもコミットもせず、変わる数だけを出す。
package main

import (
	"context"
	"flag"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/workflowdecl"
)

const filePerm = 0o644

type folder struct {
	root   string
	dryRun bool
	out    *log.Logger
}

func main() {
	log.SetFlags(0)

	dir, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	if err := run(context.Background(), dir, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New("remove-doc-language", stderr)
	lang := flags.String("lang", "", "残す言語（en / ja / both）。both はどちらも残し、印だけを落とす")

	if _, err := cliargs.Parse(flags, args, 0); xerrors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}

	choice := language(*lang)
	if commitSubject(choice) == "" {
		return errLanguage
	}

	root, err := reporoot.From(dir)
	if err != nil {
		return err
	}

	f := folder{root: root, dryRun: *dryRun, out: log.New(stdout, "", 0)}

	return f.fold(ctx, choice)
}

func (f folder) fold(ctx context.Context, choice language) error {
	if !f.dryRun {
		if err := gitcommit.EnsureClean(ctx, f.root); err != nil {
			return err
		}
	}

	// 基準値が壊れていれば、書き換えを始める前に止まる。
	hasBaseline, err := f.hasBaseline()
	if err != nil {
		return err
	}

	source, err := f.load(ctx)
	if err != nil {
		return err
	}

	operations, err := plan(choice, source)
	if err != nil {
		return err
	}

	touched, err := f.apply(operations)
	if err != nil {
		return err
	}

	var declared []string
	if choice != both {
		if declared, err = files.Remove(f.root, removedPaths(), f.dryRun); err != nil {
			return err
		}
	}

	f.summarize(choice, len(operations), len(touched), declared)

	if f.dryRun {
		f.out.Printf("  → コミット予定: %s", commitSubject(choice))
		f.out.Print("\nドライラン: 書き込みもコミットもしていません。")

		return nil
	}

	cleaned, err := f.removeItself(hasBaseline)
	if err != nil {
		return err
	}

	return f.commit(ctx, slices.Concat(touched, declared, cleaned), commitSubject(choice))
}

func (f folder) hasBaseline() (bool, error) {
	_, err := markerbaseline.Read(f.path(markerbaseline.File))
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return err == nil, err
}

// load は、追跡しているファイルのうち、走査するものの本文を読む。
// シンボリックリンクは指す先を 2 回書き換えることになるので、作業ツリーから消えているファイルと一緒に除く。
func (f folder) load(ctx context.Context) (contents, error) {
	tracked, err := gitcommit.TrackedFiles(ctx, f.root)
	if err != nil {
		return nil, err
	}

	source := contents{}

	for _, file := range tracked {
		if !isTarget(file) || isUnder(file, selfDestructPaths()) {
			continue
		}

		info, err := os.Lstat(f.path(file))
		if xerrors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
			continue
		}

		if err != nil {
			return nil, xerrors.Wrap(err, file+" の有無を確かめられません")
		}

		content, err := os.ReadFile(f.path(file))
		if err != nil {
			return nil, xerrors.Wrap(err, file+" を読めません")
		}

		source[file] = string(content)
	}

	return source, nil
}

// apply は、operations を順に行い、変わるパスを返す。
func (f folder) apply(operations []operation) ([]string, error) {
	var touched []string

	for _, op := range operations {
		touched = append(touched, op.paths()...)

		if f.dryRun {
			continue
		}

		if op.remove != "" {
			if err := os.Remove(f.path(op.remove)); err != nil {
				return nil, xerrors.Wrap(err, op.remove+" を消せません")
			}
		}

		if op.write != "" {
			if err := os.WriteFile(f.path(op.write), []byte(op.content), filePerm); err != nil {
				return nil, xerrors.Wrap(err, op.write+" を書き込めません")
			}
		}
	}

	return touched, nil
}

func (f folder) summarize(choice language, operations, touched int, declared []string) {
	if choice == both {
		f.out.Printf("▶ %d 件のファイルから言語選択のマーカーを解決しました（both）", operations)
	} else {
		f.out.Printf("▶ %d 件のファイルを畳みました（%s）", operations, choice)
	}

	f.out.Printf("  - 削除 / 改名 / 書き換え: %d パス", touched)

	for _, file := range declared {
		f.out.Printf("  - 撤去: %s", file)
	}
}

// removeItself は、このツールと、それを指す宣言を消し、変わったパスを返す。
func (f folder) removeItself(hasBaseline bool) ([]string, error) {
	removed, err := files.Remove(f.root, selfDestructPaths(), false)
	if err != nil {
		return nil, err
	}

	declarations, err := workflowdecl.Drop(f.root, selfDestructPaths(), false)
	if err != nil {
		return nil, err
	}

	changed := slices.Concat(removed, declarations)

	if !hasBaseline {
		return changed, nil
	}

	// 基準値は、このツールを消した後に数え直す。先に数えると、このツールのテストが持つ印まで入る。
	baseline, err := markerbaseline.Scan(f.root)
	if err != nil {
		return nil, err
	}

	if err := markerbaseline.Write(f.path(markerbaseline.File), baseline); err != nil {
		return nil, err
	}

	return append(changed, markerbaseline.File), nil
}

func (f folder) commit(ctx context.Context, touched []string, subject string) error {
	committed, err := gitcommit.Commit(ctx, f.root, touched, subject)
	if err != nil {
		return err
	}

	if committed {
		f.out.Printf("  → コミットしました: %s", subject)
	}

	f.out.Print("\n撤去完了。戻すにはこのコミットを git revert してください。")

	return nil
}

func (f folder) path(rel string) string {
	return filepath.Join(f.root, filepath.FromSlash(rel))
}

// plan は、choice で行う変更を求める。宣言と本文が食い違えば失敗する。
func plan(choice language, source contents) ([]operation, error) {
	if stale := source.stale(toolReplacements()); len(stale) > 0 {
		return nil, staleError(stale)
	}

	// ツールの説明は、対訳の説明より先に落とす。後にすると、消える文が「直せない行」として止まる。
	resolved, err := source.resolve(toolReplacements(), toolMarker)
	if err != nil {
		return nil, err
	}

	planned, err := planChoice(choice, resolved)
	if err != nil {
		return nil, err
	}

	changed := map[string]bool{}

	for _, op := range planned {
		for _, file := range op.paths() {
			changed[file] = true
		}
	}

	for _, op := range resolved.changedFrom(source) {
		if !changed[op.write] {
			planned = append(planned, op)
		}
	}

	return planned, nil
}

func planChoice(choice language, resolved contents) ([]operation, error) {
	if choice == both {
		return planKeepBoth(resolved)
	}

	folded, err := planFold(choice, resolved, foldRules{
		removed:      removedPaths(),
		replacements: docReplacements(),
		declared:     declaredLines(),
		allowed:      allowedMentions(),
	})
	if err != nil {
		return nil, err
	}

	if len(folded.stale) > 0 {
		return nil, staleError(folded.stale)
	}

	if len(folded.unresolved) > 0 {
		return nil, unresolvedError(folded.unresolved)
	}

	return folded.operations, nil
}

// Package main は、資格情報かライセンス費用が要るスキャナを撤去し、製品ごとにコミットするツール。
//
//	remove-licensed-scanners [--dry-run]    dry-run では、書き込みもコミットもせず、撤去する内容だけを出す
package main

import (
	"context"
	"flag"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/workflowdecl"
)

const (
	pinFile           = ".github/actions-pin.toml"
	docsCommitSubject = "Docs: 撤去したスキャナの記述を README から落とす"
	setupDir          = "scripts/setup"
	toolName          = "remove-licensed-scanners"
	toolDir           = setupDir + "/" + toolName
	sharedDir         = "lib"
)

type remover struct {
	root   string
	dryRun bool
	out    *log.Logger
	// gone は、撤去した製品のパス。dry-run では、まだファイルが残っている。
	gone []string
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
	flags, dryRun := cliargs.New(toolName, stderr)
	if _, err := cliargs.Parse(flags, args, 0); xerrors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}

	root, err := reporoot.From(dir)
	if err != nil {
		return err
	}

	r := &remover{root: root, dryRun: *dryRun, out: log.New(stdout, "", 0)}

	return r.removeAll(ctx, scanners())
}

func (r *remover) removeAll(ctx context.Context, targets []scanner) error {
	if err := gitcommit.EnsureClean(ctx, r.root); err != nil {
		return err
	}

	if err := r.checkTargets(targets); err != nil {
		return err
	}

	var removed []scanner

	for _, target := range targets {
		done, err := r.remove(ctx, target)
		if err != nil {
			return err
		}

		if done {
			removed = append(removed, target)
		}
	}

	if len(removed) > 0 {
		if err := r.removeDocs(ctx, removed); err != nil {
			return err
		}
	}

	switch {
	case len(removed) == 0:
		r.out.Print("\n撤去する物はありませんでした。")
	case r.dryRun:
		r.out.Print("\nドライラン: 書き込みもコミットもしていません。")
	default:
		r.out.Print("\n撤去完了: 製品ごとにコミットを積みました。" +
			"1 つだけ戻すには該当コミットを git revert してください（README の記述は戻りません）。")
	}

	r.out.Print("SONAR_TOKEN を登録済みの場合は、併せて削除してください（スクリプトからは操作できません）。")

	return nil
}

// remove は、target を撤去してコミットし、撤去の対象だったかを返す。撤去済みなら false を返す。
func (r *remover) remove(ctx context.Context, target scanner) (bool, error) {
	r.out.Printf("\n▶ %s", target.label)

	present, err := r.countPresent(target.paths)
	if err != nil {
		return false, err
	}

	if present == 0 {
		r.out.Print("  - 撤去済みのため変更はありません")

		return false, nil
	}

	transform := target.transformer(present)

	if err := r.checkEdits(target, transform); err != nil {
		return false, err
	}

	gone, err := r.gonePaths(target)
	if err != nil {
		return false, err
	}

	baseline, err := r.prunedBaseline(gone)
	if err != nil {
		return false, err
	}

	removable, err := r.removable(gone)
	if err != nil {
		return false, err
	}

	touched, err := files.Remove(r.root, removable, r.dryRun)
	if err != nil {
		return false, err
	}

	r.gone = append(r.gone, gone...)

	changed, err := r.edit(target, transform)
	if err != nil {
		return false, err
	}

	touched = append(touched, changed...)

	if baseline != nil {
		touched = append(touched, markerbaseline.File)

		if err := r.writeBaseline(baseline); err != nil {
			return false, err
		}
	}

	return true, r.commit(ctx, touched, target.commitSubject)
}

// gonePaths は、target と一緒に消すパスを返す。この道具も消すときは、共有の部品を、使う道具がほかに残らない場合だけ含める。
func (r *remover) gonePaths(target scanner) ([]string, error) {
	paths := target.allPaths()
	if !slices.Contains(paths, toolDir) {
		return paths, nil
	}

	entries, err := os.ReadDir(filepath.Join(r.root, filepath.FromSlash(setupDir)))
	if err != nil {
		return nil, xerrors.Wrap(err, setupDir+" を読めません")
	}

	survives := slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return entry.IsDir() && entry.Name() != sharedDir && entry.Name() != toolName
	})
	if survives {
		return paths, nil
	}

	return append(paths, setupDir+"/"+sharedDir), nil
}

func (r *remover) countPresent(paths []string) (int, error) {
	count := 0

	for _, rel := range paths {
		present, err := r.exists(rel)
		if err != nil {
			return 0, err
		}

		if !present {
			continue
		}

		empty, err := r.isEmptyDir(rel)
		if err != nil {
			return 0, err
		}

		if !empty {
			count++
		}
	}

	return count, nil
}

// isEmptyDir は、rel が、中にファイルの無いフォルダかを返す。git は空のフォルダを持たないので、消しても
// コミットに入らず、git add に渡すと失敗する。
func (r *remover) isEmptyDir(rel string) (bool, error) {
	dir := filepath.Join(r.root, filepath.FromSlash(rel))

	info, err := os.Lstat(dir)
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, xerrors.Wrap(err, rel+" の有無を確かめられません")
	}

	if !info.IsDir() {
		return false, nil
	}

	empty := true

	err = fs.WalkDir(os.DirFS(dir), ".", func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		empty = false

		return fs.SkipAll
	})
	if err != nil {
		return false, xerrors.Wrap(err, rel+" の中を確かめられません")
	}

	return empty, nil
}

// removable は、paths から空のフォルダを除いて返す。
func (r *remover) removable(paths []string) ([]string, error) {
	kept := make([]string, 0, len(paths))

	for _, rel := range paths {
		empty, err := r.isEmptyDir(rel)
		if err != nil {
			return nil, err
		}

		if !empty {
			kept = append(kept, rel)
		}
	}

	return kept, nil
}

// checkEdits は、target の宣言を、残るファイルのいまの本文から取り除けることを、書かずに確かめる。
func (r *remover) checkEdits(target scanner, transform transformer) error {
	if _, err := workflowdecl.Drop(r.root, target.allPaths(), true); err != nil {
		return err
	}

	if err := r.checkPinFile(); err != nil {
		return err
	}

	_, err := r.applyEdits(target.workflowEdits, transform, true)

	return err
}

// checkPinFile は、lockfile が在れば、読み書きできることを確かめる。
func (r *remover) checkPinFile() error {
	present, err := r.exists(pinFile)
	if err != nil || !present {
		return err
	}

	return files.EnsureWritable(filepath.Join(r.root, filepath.FromSlash(pinFile)))
}

// applyEdits は、declared をそれぞれのファイルに transform で当て、変わったファイルを返す。
func (r *remover) applyEdits(declared []edits, transform transformer, dryRun bool) ([]string, error) {
	var changed []string

	for _, entry := range declared {
		updated, err := files.Update(r.root, entry.file, func(content string) (string, error) {
			return transform(entry, content)
		}, dryRun)
		if err != nil {
			return nil, err
		}

		if updated {
			changed = append(changed, entry.file)
		}
	}

	return changed, nil
}

// prunedBaseline は、印の行数の基準値から、paths とその下に在るファイルの項目だけを除いて返す。
// 先に消えていたファイルの項目などの食い違いは、照合が見つけられるように残す。基準値が無いか、除く項目が無ければ nil を返す。
func (r *remover) prunedBaseline(paths []string) (markerbaseline.Baseline, error) {
	name := filepath.Join(r.root, filepath.FromSlash(markerbaseline.File))

	baseline, err := markerbaseline.Read(name)
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // 直すものが無いことを表す
	}

	if err != nil {
		return nil, err
	}

	before := len(baseline)

	for _, rel := range slices.Collect(maps.Keys(baseline)) {
		if !slices.ContainsFunc(paths, func(gone string) bool { return rel == gone || strings.HasPrefix(rel, gone+"/") }) {
			continue
		}

		present, err := r.exists(rel)
		if err != nil {
			return nil, err
		}

		if present {
			delete(baseline, rel)
		}
	}

	if len(baseline) == before {
		return nil, nil //nolint:nilnil // 直すものが無いことを表す
	}

	return baseline, files.EnsureWritable(name)
}

func (r *remover) writeBaseline(baseline markerbaseline.Baseline) error {
	if r.dryRun {
		return nil
	}

	return markerbaseline.Write(filepath.Join(r.root, filepath.FromSlash(markerbaseline.File)), baseline)
}

// edit は、残るファイルから target の宣言を取り除き、変わったファイルを返す。
func (r *remover) edit(target scanner, transform transformer) ([]string, error) {
	changed, err := workflowdecl.Drop(r.root, target.allPaths(), r.dryRun)
	if err != nil {
		return nil, err
	}

	edited, err := r.applyEdits(target.workflowEdits, transform, r.dryRun)
	if err != nil {
		return nil, err
	}

	changed = append(changed, edited...)

	surviving, err := r.survivingContents()
	if err != nil {
		return nil, err
	}

	var orphans, kept []string

	for _, key := range target.pinKeys {
		if isPinReferenced(key, surviving) {
			kept = append(kept, key)
		} else {
			orphans = append(orphans, key)
		}
	}

	updated, err := files.Update(r.root, pinFile, func(content string) (string, error) {
		return removePins(content, orphans), nil
	}, r.dryRun)
	if err != nil {
		return nil, err
	}

	if updated {
		changed = append(changed, pinFile)
	}

	for _, key := range kept {
		r.out.Printf("  - lockfile の %s は他から参照が残っているため保持しました", key)
	}

	return changed, nil
}

// survivingContents は、撤去した後に残るワークフローとアクションの本文を返す。
func (r *remover) survivingContents() ([]string, error) {
	var contents []string

	for _, dir := range []string{".github/workflows", ".github/actions"} {
		present, err := r.exists(dir)
		if err != nil {
			return nil, err
		}

		if !present {
			continue
		}

		base := filepath.Join(r.root, filepath.FromSlash(dir))

		names, err := files.List(base, func(string) bool { return false }, func(rel string) bool {
			return !slices.Contains(r.gone, dir+"/"+rel)
		})
		if err != nil {
			return nil, err
		}

		for _, name := range names {
			content, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(name))) //nolint:gosec // 走査で見つけたリポジトリ内のファイル
			if err != nil {
				return nil, xerrors.Wrap(err, dir+"/"+name+" を読めません")
			}

			contents = append(contents, string(content))
		}
	}

	return contents, nil
}

// checkTargets は、何かを消す前に、targets のうちこれから撤去する製品の宣言を、残るファイルと文書に当てられることを
// 確かめる。前の製品をコミットした後で止まると、その製品の記述が文書に残り、撤去し直しても消えない。
func (r *remover) checkTargets(targets []scanner) error {
	var remaining []scanner

	for _, target := range targets {
		present, err := r.countPresent(target.paths)
		if err != nil {
			return err
		}

		if present == 0 {
			continue
		}

		if err := r.checkEdits(target, target.transformer(present)); err != nil {
			return err
		}

		if _, err := r.gonePaths(target); err != nil {
			return err
		}

		remaining = append(remaining, target)
	}

	_, err := r.updateDocs(remaining, true)

	return err
}

// removeDocs は、removed の記述を文書から取り除き、変わった文書が在れば 1 つのコミットにまとめる。
func (r *remover) removeDocs(ctx context.Context, removed []scanner) error {
	r.out.Print("\n▶ ドキュメント")

	changed, err := r.updateDocs(removed, r.dryRun)
	if err != nil {
		return err
	}

	if len(changed) == 0 {
		r.out.Print("  - 撤去済みのため変更はありません")

		return nil
	}

	return r.commit(ctx, changed, docsCommitSubject)
}

// updateDocs は、targets の記述を、製品の順に文書から取り除き、変わった文書を返す。
func (r *remover) updateDocs(targets []scanner, dryRun bool) ([]string, error) {
	order, docs, err := r.readDocs(targets)
	if err != nil {
		return nil, err
	}

	for _, target := range targets {
		docs, err = withoutDeclared(docs, target.docEdits)
		if err != nil {
			return nil, err
		}
	}

	var changed []string

	for _, file := range order {
		updated, err := files.Update(r.root, file, func(string) (string, error) { return docs[file], nil }, dryRun)
		if err != nil {
			return nil, err
		}

		if updated {
			changed = append(changed, file)
		}
	}

	return changed, nil
}

// readDocs は、targets が宣言した文書の、宣言した順の名前と本文を返す。無い文書は含めない。
func (r *remover) readDocs(targets []scanner) ([]string, map[string]string, error) {
	var order []string

	docs := map[string]string{}

	for _, target := range targets {
		for _, declared := range target.docEdits {
			if _, seen := docs[declared.file]; seen {
				continue
			}

			_, err := files.Update(r.root, declared.file, func(content string) (string, error) {
				order = append(order, declared.file)
				docs[declared.file] = content

				return content, nil
			}, true)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	return order, docs, nil
}

// commit は、touched を出力してコミットする。dry-run では、コミットする代わりに題を出す。
func (r *remover) commit(ctx context.Context, touched []string, subject string) error {
	for _, file := range touched {
		r.out.Printf("  - %s", file)
	}

	if r.dryRun {
		r.out.Printf("  → コミット予定: %s", subject)

		return nil
	}

	committed, err := gitcommit.Commit(ctx, r.root, touched, subject)
	if err != nil {
		return err
	}

	if committed {
		r.out.Printf("  → コミットしました: %s", subject)
	}

	return nil
}

func (r *remover) exists(rel string) (bool, error) {
	_, err := os.Stat(filepath.Join(r.root, filepath.FromSlash(rel)))
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, xerrors.Wrap(err, rel+" の有無を確かめられません")
	}

	return true, nil
}

// Package main は、サンプルの撤去に過不足が無いことを確かめ、通ったら撤去の記録と自分を消す。
//
// scripts/setup/lib を import しない。撤去の道具が最後の利用者として先に消すことがあり、残っていないとビルドできない。
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"
)

const (
	selfDir           = "scripts/setup/verify-sample-removal"
	snapshotFile      = "scripts/setup/.sample-removal-snapshot.json"
	openapiEntrypoint = "openapi/openapi.yaml"
	componentsDir     = "openapi/components"
	migrationsDir     = "database/migrations"
	unreadable        = " を読めません"
	retiredSuffix     = ".retired"
)

var (
	errArguments  = xerrors.New("引数は受け取りません")
	errNoSnapshot = xerrors.New("撤去の記録が見つかりません（remove-sample-api 未実行の可能性）")
	yamlFile      = regexp.MustCompile(`\.ya?ml$`)
	errEmptyHelp  = xerrors.New("make help の出力が空です")
	searchedDirs  = []string{"internal", "cmd"}
	// 親の git のフックと make が渡す、対象のリポジトリか make の動きを替える変数。
	inheritedVariables = []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
		"MAKEFILES", "MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS", "MAKELEVEL",
	}
)

// command は、root で外部のコマンドを走らせ、標準出力を返す。
type command func(ctx context.Context, root, name string, args ...string) (string, error)

type incompleteError struct {
	failures []string
}

// Error は、見つかった過不足を 1 行に 1 件ずつ返す。
func (e *incompleteError) Error() string {
	return "サンプル削除の検証に失敗しました:\n  - " + strings.Join(e.failures, "\n  - ")
}

func main() {
	os.Exit(execute(context.Background(), os.Getwd, os.Args[1:], os.Stdout, os.Stderr))
}

func execute(ctx context.Context, getwd func() (string, error), args []string, stdout, stderr io.Writer) int {
	root, err := currentRoot(getwd)
	if err == nil {
		err = run(ctx, root, output, args, stdout)
	}

	if err == nil {
		return 0
	}

	label := "❌ 検証エラー: "
	if incomplete := (*incompleteError)(nil); xerrors.As(err, &incomplete) {
		label = "❌ "
	}

	_, _ = fmt.Fprintf(stderr, "%s%v\n", label, err)

	return 1
}

func currentRoot(getwd func() (string, error)) (string, error) {
	dir, err := getwd()
	if err != nil {
		return "", xerrors.Wrap(err, "作業ディレクトリが分かりません")
	}

	return reporoot.From(dir)
}

func run(ctx context.Context, root string, start command, args []string, stdout io.Writer) error {
	if len(args) > 0 {
		return xerrors.Wrap(errArguments, strings.Join(args, " "))
	}

	_, _ = io.WriteString(stdout, "🔍 サンプル削除の検証を開始します（過不足・残留参照・定義の孤立・ツール自消滅）。\n")

	found, err := collect(ctx, root, start)
	if err != nil {
		return err
	}

	if len(found.missing) > 0 {
		_, _ = fmt.Fprintf(stdout, "撤去を始める前から無かった %d 件のパスは、登録外の削除に数えません。\n", len(found.missing))
	}

	if failures := findFailures(found); len(failures) > 0 {
		return &incompleteError{failures: failures}
	}

	if err := selfDestruct(root); err != nil {
		return err
	}

	_, _ = io.WriteString(stdout, "✅ 過不足なく削除・残留なしを確認し、削除確認スクリプトも自消滅しました。\n")

	return nil
}

func collect(ctx context.Context, root string, start command) (evidence, error) {
	snapshot, err := readSnapshot(root)
	if err != nil {
		return evidence{}, err
	}

	deleted, err := readDeletions(ctx, root, start, snapshot.BaseCommit)
	if err != nil {
		return evidence{}, err
	}

	module, err := readModule(root)
	if err != nil {
		return evidence{}, err
	}

	dangling, err := searchResidues(root, module, snapshot.Residues)
	if err != nil {
		return evidence{}, err
	}

	help, err := readMakeHelp(ctx, root, start)
	if err != nil {
		return evidence{}, err
	}

	components, err := listComponents(root)
	if err != nil {
		return evidence{}, err
	}

	migrations, err := listMigrations(root)
	if err != nil {
		return evidence{}, err
	}

	reachable, err := reachableFiles(openapiEntrypoint, func(rel string) ([]string, error) { return readRefs(root, rel) })
	if err != nil {
		return evidence{}, err
	}

	return evidence{
		registered: snapshot.RegisteredPaths,
		renumbered: snapshot.Renumbered,
		digest:     func(rel string) string { return digest(root, rel) },
		migrations: migrations,
		exists:     func(rel string) bool { return pathExists(root, rel) },
		// index から外しただけで、作業ツリーに在るファイルも出る。
		deleted:    slices.DeleteFunc(slices.Concat(deleted, snapshot.AddedBefore), func(rel string) bool { return isFile(root, rel) }),
		missing:    snapshot.MissingBefore,
		makeHelp:   help,
		dangling:   dangling,
		components: components,
		reachable:  reachable,
	}, nil
}

func pathExists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))

	return !xerrors.Is(err, fs.ErrNotExist) && !xerrors.Is(err, syscall.ENOTDIR)
}

// isFile は、rel がフォルダ以外として在るかを返す。有無を確かめられないものは、在るとする。
func isFile(root, rel string) bool {
	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))

	return pathExists(root, rel) && (err != nil || !info.IsDir())
}

// readDeletions は、base からいまの作業ツリーまでに消えたパスを返す。間に commit を挟んでいても同じ結果になる。
func readDeletions(ctx context.Context, root string, start command, base string) ([]string, error) {
	if _, err := start(ctx, root, "git", "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
		return nil, xerrors.Wrap(err, "撤去の前の commit "+base+" を、いまの履歴に確かめられません（履歴を書き換えたか、浅い clone の可能性があります）")
	}

	deleted, err := start(ctx, root, "git", "diff", "--name-only", "-z", "--no-renames", "--diff-filter=D", base, "--")
	if err != nil {
		return nil, err
	}

	return strings.FieldsFunc(deleted, func(r rune) bool { return r == 0 }), nil
}

func readSnapshot(root string) (record, error) {
	content, err := fs.ReadFile(os.DirFS(root), snapshotFile)
	if xerrors.Is(err, fs.ErrNotExist) {
		return record{}, xerrors.Wrap(errNoSnapshot, snapshotFile)
	}

	if err != nil {
		return record{}, xerrors.Wrap(err, snapshotFile+unreadable)
	}

	return parseSnapshot(content)
}

// digest は、rel の中身の SHA-256 を返す。読めなければ空文字を返す。
func digest(root, rel string) string {
	content, err := fs.ReadFile(os.DirFS(root), rel)
	if err != nil {
		return ""
	}

	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

// listMigrations は、マイグレーションの置き場に在る名前を返す。置き場が無ければ空を返す。
func listMigrations(root string) ([]string, error) {
	entries, err := fs.ReadDir(os.DirFS(root), migrationsDir)
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names, xerrors.Wrap(err, migrationsDir+unreadable)
}

func readMakeHelp(ctx context.Context, root string, start command) (string, error) {
	help, err := start(ctx, root, "make", "help")
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(help) == "" {
		return "", errEmptyHelp
	}

	return help, nil
}

func readModule(root string) (string, error) {
	content, err := fs.ReadFile(os.DirFS(root), "go.mod")
	if err != nil {
		return "", xerrors.Wrap(err, "go.mod"+unreadable)
	}

	return parseModule(string(content))
}

func searchResidues(root, module string, residues []string) ([]string, error) {
	var hits []string

	for _, dir := range searchedDirs {
		err := fs.WalkDir(os.DirFS(root), dir, func(rel string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if !entry.Type().IsRegular() || !isSearched(rel) {
				return nil
			}

			content, err := fs.ReadFile(os.DirFS(root), rel)
			if err != nil {
				return err
			}

			hits = append(hits, matchResidues(rel, withoutModule(string(content), module), residues)...)

			return nil
		})
		if err != nil {
			return nil, xerrors.Wrap(err, "残留を探せません")
		}
	}

	return hits, nil
}

func output(ctx context.Context, root, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 引数はこのファイルの固定の文字列だけ
	cmd.Dir = root
	cmd.Env = withoutInherited(os.Environ())
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return stdout.String(), xerrors.Wrap(err, name+" "+strings.Join(args, " ")+" に失敗しました: "+strings.TrimSpace(stderr.String()))
	}

	return stdout.String(), nil
}

// withoutInherited は、親が渡す、別のリポジトリを見させる変数と、make の動きを替える変数を外す。git の設定を渡す変数は残す。
func withoutInherited(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")

		return slices.Contains(inheritedVariables, name)
	})
}

func listComponents(root string) ([]string, error) {
	var found []string

	err := fs.WalkDir(os.DirFS(root), componentsDir, func(rel string, entry fs.DirEntry, err error) error {
		if rel == componentsDir && xerrors.Is(err, fs.ErrNotExist) {
			return fs.SkipAll
		}

		if err != nil {
			return err
		}

		if entry.Type().IsRegular() && yamlFile.MatchString(rel) {
			found = append(found, rel)
		}

		return nil
	})

	return found, xerrors.Wrap(err, componentsDir+" を列挙できません")
}

func readRefs(root, rel string) ([]string, error) {
	name := filepath.Join(root, filepath.FromSlash(rel))

	content, err := fs.ReadFile(os.DirFS(filepath.Dir(name)), filepath.Base(name))
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, xerrors.Wrap(err, rel+unreadable)
	}

	return extractFileRefs(string(content)), nil
}

func selfDestruct(root string) error {
	tool := filepath.Join(root, filepath.FromSlash(selfDir))
	retired := tool + retiredSuffix

	// 道具を消せなかったときに検証を走らせ直せるよう、記録は最後に消す。
	if err := os.Rename(tool, retired); err != nil {
		return xerrors.Wrap(err, selfDir+" を消せません")
	}

	if err := os.RemoveAll(retired); err != nil {
		return xerrors.Wrap(xerrors.Join(err, os.Rename(retired, tool)), selfDir+" を消せません（直した後に、検証を走らせ直せます。ファイルが欠けていれば Git で戻してください）")
	}

	err := os.Remove(filepath.Join(root, filepath.FromSlash(snapshotFile)))

	return xerrors.Wrap(err, snapshotFile+" を消せません（検証は通ったので、手で消してください）")
}

// Package main は、サンプルの撤去に過不足が無いことを確かめ、通ったら撤去の記録と自分を消す。
//
// scripts/setup/lib を import しない。撤去の道具が最後の利用者として先に消すことがあり、残っていないとビルドできない。
package main

import (
	"bytes"
	"context"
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
)

var (
	errArguments   = xerrors.New("引数は受け取りません")
	errNoSnapshot  = xerrors.New("撤去の記録が見つかりません（remove-sample-api 未実行の可能性）")
	yamlFile       = regexp.MustCompile(`\.ya?ml$`)
	danglingSearch = `grep -rniE '` + danglingPattern + `' internal/ cmd/ --include='*.go' | grep -vE '` + danglingExclude + `' || true`
	// git のフックが渡す、対象のリポジトリを替える変数。
	gitLocationVariables = []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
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

	status, err := start(ctx, root, "git", "status", "--porcelain")
	if err != nil {
		return evidence{}, err
	}

	dangling, err := start(ctx, root, "bash", "-c", danglingSearch)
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
		unchanged:  func(item renumbering) bool { return isUnchanged(ctx, root, start, item) },
		migrations: migrations,
		exists: func(rel string) bool {
			_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))

			return !xerrors.Is(err, fs.ErrNotExist) && !xerrors.Is(err, syscall.ENOTDIR)
		},
		gitStatus:  status,
		makeHelp:   readMakeHelp(ctx, root, start),
		dangling:   dangling,
		components: components,
		reachable:  reachable,
	}, nil
}

func readSnapshot(root string) (record, error) {
	content, err := fs.ReadFile(os.DirFS(root), snapshotFile)
	if xerrors.Is(err, fs.ErrNotExist) {
		return record{}, xerrors.Wrap(errNoSnapshot, snapshotFile)
	}

	if err != nil {
		return record{}, xerrors.Wrap(err, snapshotFile+" を読めません")
	}

	return parseSnapshot(content)
}

// isUnchanged は、番号を詰めたファイルの中身が、撤去の前の commit に在る元のファイルと同じかを返す。
func isUnchanged(ctx context.Context, root string, start command, item renumbering) bool {
	original, err := start(ctx, root, "git", "rev-parse", "--verify", "HEAD:"+item.From)
	if err != nil {
		return false
	}

	current, err := start(ctx, root, "git", "hash-object", "--", item.To)

	return err == nil && current == original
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

	return names, xerrors.Wrap(err, migrationsDir+" を読めません")
}

// readMakeHelp は、make help の標準出力を返す。ターゲットが消えた後は 0 以外で終わることがあるので、終わり方は見ない。
func readMakeHelp(ctx context.Context, root string, start command) string {
	help, _ := start(ctx, root, "make", "help")

	return help
}

func output(ctx context.Context, root, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 引数はこのファイルの固定の文字列だけ
	cmd.Dir = root
	cmd.Env = withoutGitVariables(os.Environ())
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return stdout.String(), xerrors.Wrap(err, name+" "+strings.Join(args, " ")+" に失敗しました: "+strings.TrimSpace(stderr.String()))
	}

	return stdout.String(), nil
}

// withoutGitVariables は、git のフックが渡す、別のリポジトリを見させる変数を外す。git の設定を渡す変数は残す。
func withoutGitVariables(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")

		return slices.Contains(gitLocationVariables, name)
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
		return nil, xerrors.Wrap(err, rel+" を読めません")
	}

	return extractFileRefs(string(content)), nil
}

func selfDestruct(root string) error {
	for _, rel := range []string{snapshotFile, selfDir} {
		if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return xerrors.Wrap(err, rel+" を消せません")
		}
	}

	return nil
}

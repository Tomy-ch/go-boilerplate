package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"

	"github.com/stretchr/testify/require"
)

// sha256Hello は、文字列 hello の SHA-256。
const sha256Hello = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

var errGetwd = xerrors.New("作業ディレクトリが消えました")

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func git(t *testing.T, root string, args ...string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git",
		"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null")
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir = root
	cmd.Env = withoutInherited(os.Environ())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// writeRecord は、いまの HEAD を撤去の前の commit とした記録を書く。more は、足す項目の JSON。
func writeRecord(t *testing.T, root, more string) {
	t.Helper()

	head, err := output(t.Context(), root, "git", "rev-parse", "HEAD")
	require.NoError(t, err)
	writeFile(t, root, snapshotFile, `{"registeredPaths":["internal/domain/user"],"residues":["usercount","usecase/product"],`+
		`"baseCommit":"`+strings.TrimSpace(head)+`"`+more+`}`)
}

// removedTree は、サンプルを消した直後の、過不足の無いリポジトリを返す。
func removedTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	writeFile(t, root, "internal/domain/user/user.go", "package user\n")
	writeFile(t, root, "go.mod", "module example\n")
	writeFile(t, root, "internal/app.go", "package app\n")
	writeFile(t, root, "cmd/root.go", "package cmd\n")
	writeFile(t, root, "makefile", "help:\n\t@echo 'make serve'\n")
	writeFile(t, root, openapiEntrypoint, "$ref: './components/schemas/Health.yaml'\n")
	writeFile(t, root, "openapi/components/schemas/Health.yaml", "type: object\n")
	writeFile(t, root, selfDir+"/main.go", "package main\n")
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "base")
	require.NoError(t, os.RemoveAll(filepath.Join(root, "internal/domain")))
	writeRecord(t, root, "")

	return root
}

// renumberedTree は、removedTree に、番号を 2 から 1 へ詰めたマイグレーションを足したリポジトリを返す。
func renumberedTree(t *testing.T) string {
	t.Helper()

	root := removedTree(t)
	writeFile(t, root, migrationsDir+"/000002_索引 追加.up.sql", "hello")
	writeFile(t, root, migrationsDir+"/000002_索引 追加.down.sql", "hello")
	git(t, root, "add", migrationsDir)
	git(t, root, "commit", "-q", "-m", "migration", "--", migrationsDir)

	for _, direction := range []string{"up", "down"} {
		require.NoError(t, os.Rename(
			filepath.Join(root, migrationsDir, "000002_索引 追加."+direction+".sql"),
			filepath.Join(root, migrationsDir, "000001_索引 追加."+direction+".sql"),
		))
	}

	writeRecord(t, root, `,"renumbered":[`+
		`{"from":"database/migrations/000002_索引 追加.up.sql","to":"database/migrations/000001_索引 追加.up.sql","sha256":"`+sha256Hello+`"},`+
		`{"from":"database/migrations/000002_索引 追加.down.sql","to":"database/migrations/000001_索引 追加.down.sql","sha256":"`+sha256Hello+`"}]`)

	return root
}

// lock は、ディレクトリ name の権限を mode にし、テストの後に消せる権限へ戻す。
func lock(t *testing.T, name string, mode fs.FileMode) {
	t.Helper()

	parent, err := os.OpenRoot(filepath.Dir(name))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, parent.Close()) })

	require.NoError(t, parent.Chmod(filepath.Base(name), mode))
	t.Cleanup(func() { require.NoError(t, parent.Chmod(filepath.Base(name), 0o700)) })
}

func at(dir string) func() (string, error) {
	return func() (string, error) { return dir, nil }
}

func repository(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"

	"github.com/stretchr/testify/require"
)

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
	cmd.Env = withoutGitVariables(os.Environ())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// removedTree は、サンプルを消した直後の、過不足の無いリポジトリを返す。
func removedTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	writeFile(t, root, "internal/domain/user/user.go", "package user\n")
	writeFile(t, root, "internal/app.go", "package app\n")
	writeFile(t, root, "cmd/root.go", "package cmd\n")
	writeFile(t, root, "makefile", "help:\n\t@echo 'make serve'\n")
	writeFile(t, root, openapiEntrypoint, "$ref: './components/schemas/Health.yaml'\n")
	writeFile(t, root, "openapi/components/schemas/Health.yaml", "type: object\n")
	writeFile(t, root, snapshotFile, `{"registeredPaths":["internal/domain/user"]}`)
	writeFile(t, root, selfDir+"/main.go", "package main\n")
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "base")
	require.NoError(t, os.RemoveAll(filepath.Join(root, "internal/domain")))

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

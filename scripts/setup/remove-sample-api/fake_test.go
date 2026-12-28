package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markertree"

	"github.com/stretchr/testify/require"
)

const checksJSON = `{"checks":[{"workflow":"sample-removal-check.yaml"},{"workflow":"go-lint.yaml"}]}`

var errWrite = xerrors.New("書けません")

// sampleRemoval は、sampleTree を撤去した結果。
var sampleRemoval = removal{
	deleted:    []string{"internal/domain/user", "scripts/setup/remove-sample-api"},
	stripped:   []markertree.File{{Path: "internal/app.go", Removed: 3}},
	undeclared: []string{".github/settings/checks.json"},
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) {
	return 0, errWrite
}

func newTree(t *testing.T, contents map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for rel, content := range contents {
		name := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
		require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
	}

	return root
}

// sampleTree は、消すもの、印を持つもの、残すものを 1 つずつ持つ木を返す。
func sampleTree(t *testing.T) string {
	t.Helper()

	root := newTree(t, map[string]string{
		"internal/domain/user/user.go":                "package user\n",
		"internal/app.go":                             "package app\n\n// " + marker + ":begin\nvar sample = 1\n// " + marker + ":end\nvar core = 2\n",
		"docs/rules.md":                               "規則\n",
		".github/settings/checks.json":                checksJSON,
		"scripts/lint/marker-baseline/baseline.json":  "{\n  \"internal/app.go\": 2\n}\n",
		"scripts/setup/lib/files.go":                  "package lib\n",
		"scripts/setup/remove-sample-api/main.go":     "package main\n",
		"scripts/setup/verify-sample-removal/main.go": "package main\n",
		"scripts/setup/replace-module/main.go":        "package main\n",
	})
	commitTree(t, root)

	return root
}

func git(t *testing.T, root string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git",
		"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null")
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir = root
	// フックから動かすと、別のリポジトリを指す変数が渡る。
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	return string(out)
}

func commitTree(t *testing.T, root string) {
	t.Helper()

	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "base")
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()

	found, err := files.List(root, func(rel string) bool { return rel == ".git" }, func(string) bool { return true })
	require.NoError(t, err)

	contents := map[string]string{}
	for _, rel := range found {
		contents[rel] = read(t, root, rel)
	}

	return contents
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := fs.ReadFile(os.DirFS(root), rel)
	require.NoError(t, err)

	return string(content)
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

func repository(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

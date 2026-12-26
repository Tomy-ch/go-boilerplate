// Package lib_test は、初期設定の道具の Go のソースが守る約束を検査する。
package lib_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/files"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func repository(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

func moduleName(t *testing.T, root string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, "go.mod"))
	require.NoError(t, err)

	line, _, _ := strings.Cut(string(content), "\n")
	name, found := strings.CutPrefix(strings.TrimSpace(line), "module ")
	require.True(t, found)

	return name
}

func sources(t *testing.T, root string) []string {
	t.Helper()

	setup := filepath.Join(root, "scripts", "setup")
	found, err := files.List(setup, func(string) bool { return false }, func(rel string) bool {
		return path.Ext(rel) == ".go"
	})
	require.NoError(t, err)
	require.NotEmpty(t, found)

	for i, rel := range found {
		found[i] = filepath.Join(setup, filepath.FromSlash(rel))
	}

	return found
}

func Test_Sources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("撤去の途中で消えるパッケージを import しない", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			module := moduleName(t, root)

			for _, name := range sources(t, root) {
				if strings.HasSuffix(name, "_test.go") {
					continue
				}

				file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
				require.NoError(t, err)

				for _, spec := range file.Imports {
					imported, err := strconv.Unquote(spec.Path.Value)
					require.NoError(t, err)

					assert.True(t, isAllowed(imported, module), "%s: %s", name, imported)
				}
			}
		})

		t.Run("import のほかにモジュール名を書かない", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			module := moduleName(t, root)

			for _, name := range sources(t, root) {
				content, err := os.ReadFile(name)
				require.NoError(t, err)

				assert.NotContains(t, withoutImports(t, name, string(content)), module, name)
			}
		})
	})
}

func isAllowed(imported, module string) bool {
	rest, own := strings.CutPrefix(imported, module+"/")
	if !own {
		first, _, _ := strings.Cut(imported, "/")

		return !strings.Contains(first, ".")
	}

	return rest == "pkg/xerrors" || rest == "scripts/lib/reporoot" || strings.HasPrefix(rest, "scripts/setup/")
}

func withoutImports(t *testing.T, name, content string) string {
	t.Helper()

	set := token.NewFileSet()
	file, err := parser.ParseFile(set, name, content, parser.ImportsOnly)
	require.NoError(t, err)

	var rest strings.Builder

	start := 0

	for _, decl := range file.Decls {
		if general, ok := decl.(*ast.GenDecl); ok && general.Tok == token.IMPORT {
			rest.WriteString(content[start:set.Position(general.Pos()).Offset])
			start = set.Position(general.End()).Offset
		}
	}

	return rest.String() + content[start:]
}

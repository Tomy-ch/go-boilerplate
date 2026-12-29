package sqlaudit

// sample-api:begin

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sourceQueryNames(t *testing.T) map[string]bool {
	t.Helper()
	calls, literals := regexp.MustCompile(`\.WithQueryName\(`), regexp.MustCompile(`\.WithQueryName\(\s*[^,()]+,\s*"([^"\\]+)"`)
	comments := regexp.MustCompile(`(?m)^\s*//.*$`)
	names := map[string]bool{}
	root := filepath.Join(moduleRoot, "internal")
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (strings.HasSuffix(d.Name(), "fixture") || strings.HasSuffix(filepath.ToSlash(path), "daoexpr/internal/sample")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := pkgfs.OS{}.ReadFile(path)
		if err != nil {
			return err
		}
		source = comments.ReplaceAll(source, nil)
		found := literals.FindAllSubmatch(source, -1)
		assert.Len(t, calls.FindAll(source, -1), len(found), path)
		for _, m := range found {
			names[string(m[1])] = true
		}
		return nil
	}))
	return names
}

func Test_queryNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品が付ける query_name は、監査で流すか、対象外の理由がある", func(t *testing.T) {
			t.Parallel()
			spec := loadExpectations(t)
			listed := map[string]bool{}
			for _, name := range spec.observedQueryNames() {
				listed[name] = true
			}
			for _, e := range spec.ExcludedQueries {
				for _, name := range e.Names {
					listed[name] = true
				}
			}
			assert.Equal(t, sourceQueryNames(t), listed)
		})
	})
}

// sample-api:end

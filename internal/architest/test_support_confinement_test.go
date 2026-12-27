package architest

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEgressGuardBypassIsConfinedToTestSupport は、_test.go 以外で接続先の検査を外す関数を参照するファイルが、
// testing を import するものに限られることを機械検証する。
func TestEgressGuardBypassIsConfinedToTestSupport(t *testing.T) {
	t.Parallel()

	bypasses := []string{"NewNoopHTTPClientTransport", "permissiveDialControl"}
	declared := make(map[string]int, len(bypasses))
	var violations []string
	for _, root := range moduleSubdirs(t, "cmd", "internal", "pkg", "scripts") {
		files := 0
		err := walkProductionGoFiles(root, func(path string, content []byte) {
			files++
			for _, name := range bypasses {
				declared[name] += countFuncDecls(content, name)
				_, outside := collectOutsideTestSupport(content, path, name)
				violations = append(violations, outside...)
			}
		})
		require.NoError(t, err)
		require.NotZero(t, files, "%s の Go ファイルが 0 件（走査を疑う）", root)
	}

	for _, name := range bypasses {
		require.Equal(t, 1, declared[name], "%s の宣言が 1 件ではない（改名したなら、この検査の名前も直すこと）", name)
	}

	sort.Strings(violations)
	assert.Empty(t, violations,
		"production code が接続先の検査を外している。transport は NewHTTPClientTransport で作ること。")
}

func Test_collectOutsideTestSupport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("testing を import しないファイルは、関数の値としての参照も挙げる", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				`import "go-boilerplate/internal/config"`,
				"var build = config.MockConfigForTest",
			), "module.go", "MockConfigForTest")

			assert.Equal(t, 1, users)
			assert.Equal(t, []string{
				"module.go:2: テストの支援ではないファイルの MockConfigForTest: var build = config.MockConfigForTest",
			}, got)
		})

		t.Run("testing に似た名前の import と、import ではない文字列は、支援とみなさない", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				"import (",
				"\t\"net/http/httptest\"",
				"\t\"testing/fstest\"",
				")",
				"var names = []string{",
				"\t\"testing\",",
				"}",
				"var build = config.MockConfigForTest",
			), "module.go", "MockConfigForTest")

			assert.Equal(t, 1, users)
			assert.Len(t, got, 1)
		})

		t.Run("単独の import で testing を読むファイルは挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				`import "testing"`,
				"var build = config.MockConfigForTest",
			), "test_kit.go", "MockConfigForTest")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("別名の import で testing を読むファイルは挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				`import stdtesting "testing"`,
				"var build = config.MockConfigForTest",
			), "test_kit.go", "MockConfigForTest")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("raw string の import で testing を読むファイルは挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				"import `testing`",
				"var build = config.MockConfigForTest",
			), "test_kit.go", "MockConfigForTest")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("まとめた import で testing を読むファイルは、行末のコメントがあっても挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				"import (",
				"\t\"context\"",
				"\t\"testing\" // 支援",
				")",
				"var build = config.MockConfigForTest",
			), "test_kit.go", "MockConfigForTest")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("別名とドットの import を通した参照も挙げる", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				`import egress "go-boilerplate/internal/observability/httpclient"`,
				`import . "go-boilerplate/internal/observability/httpclient"`,
				"func build() { _ = egress.NewNoopHTTPClientTransport(nil) }",
				"func buildDot() { _ = NewNoopHTTPClientTransport(nil) }",
			), "module.go", "NewNoopHTTPClientTransport")

			assert.Equal(t, 2, users)
			assert.Equal(t, []string{
				"module.go:3: テストの支援ではないファイルの NewNoopHTTPClientTransport: " +
					"func build() { _ = egress.NewNoopHTTPClientTransport(nil) }",
				"module.go:4: テストの支援ではないファイルの NewNoopHTTPClientTransport: " +
					"func buildDot() { _ = NewNoopHTTPClientTransport(nil) }",
			}, got)
		})

		t.Run("import の無い、同じパッケージの別ファイルからの参照も挙げる", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource("var control = permissiveDialControl"), "module.go", "permissiveDialControl")

			assert.Equal(t, 1, users)
			assert.Equal(t, []string{
				"module.go:1: テストの支援ではないファイルの permissiveDialControl: var control = permissiveDialControl",
			}, got)
		})

		t.Run("宣言、コメント、文字列の中の名前は参照に数えない", func(t *testing.T) {
			t.Parallel()

			users, got := collectOutsideTestSupport(goSource(
				"// MockConfigForTest を使わない。",
				"func MockConfigForTest() {}",
				`const name = "MockConfigForTest"`,
			), "module.go", "MockConfigForTest")

			assert.Zero(t, users)
			assert.Empty(t, got)
		})
	})
}

func Test_countFuncDecls(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ名前の関数の宣言だけを数える", func(t *testing.T) {
			t.Parallel()

			got := countFuncDecls(goSource(
				"// func target() {}",
				"func target() {}",
				"func (r receiver) target() {}",
				"func targetOther() {}",
				"func caller() { target() }",
			), "target")

			assert.Equal(t, 1, got)
		})
	})
}

func collectOutsideTestSupport(content []byte, file, name string) (int, []string) {
	lines := strings.Split(string(content), "\n")
	tokens := scanGoTokens(content)
	var refs []string
	for i, tok := range tokens {
		if tok.text == name && tokenText(tokens, i-1) != "func" {
			refs = append(refs, describe(file, tok.line-1, lines[tok.line-1], "テストの支援ではないファイルの "+name))
		}
	}
	if importsTesting(tokens) {
		return len(refs), nil
	}
	return len(refs), refs
}

func countFuncDecls(content []byte, name string) int {
	tokens := scanGoTokens(content)
	count := 0
	for i, tok := range tokens {
		if isTopLevel(tok, "func") && tokenText(tokens, i+1) == name {
			count++
		}
	}
	return count
}

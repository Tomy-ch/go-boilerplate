package architest

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCleanupDoesNotUseCanceledContext は、t.Cleanup へ渡す式が、同じ t の Context() を取り消されたまま使わないことを機械検証する。
// Cleanup の外で作った変数と、呼び出した先の関数の中は見ない。
func TestCleanupDoesNotUseCanceledContext(t *testing.T) {
	t.Parallel()

	cleanups := 0
	var violations []string
	for _, root := range moduleSubdirs(t, "cmd", "internal", "pkg", "scripts") {
		err := walkFiles(root, isGoFile, func(path string, content []byte) {
			if !isTestSource(path, content) {
				return
			}
			found, canceled := collectCanceledCleanups(content, repoRelative(moduleRoot(t), path))
			cleanups += found
			violations = append(violations, canceled...)
		}, "testdata", dependencyTreeDir)
		require.NoError(t, err)
	}

	require.NotZero(t, cleanups, "Cleanup の呼び出しが 0 件（走査か字句の読み取りを疑う）")

	sort.Strings(violations)
	assert.Empty(t, violations,
		"Cleanup の中の t.Context() は取り消し済みで、片付けが失敗する。context.WithoutCancel(t.Context()) を使うこと。")
}

func collectCanceledCleanups(content []byte, file string) (int, []string) {
	lines := strings.Split(string(content), "\n")
	tokens := scanGoTokens(content)
	cleanups := 0
	var violations []string
	for i := 0; i < len(tokens); i++ {
		if tokens[i].text != "." || tokenText(tokens, i+1) != "Cleanup" || tokenText(tokens, i+2) != "(" {
			continue
		}
		cleanups++
		rest := tokens[i+2:]
		args := rest[:len(rest)-len(skipGroup(rest, "(", ")"))]
		for _, tok := range canceledContexts(args, tokenText(tokens, i-1)) {
			violations = append(violations, describe(file, tok.line-1, lines[tok.line-1], "Cleanup の中の t.Context()"))
		}
		i += 1 + len(args)
	}
	return cleanups, violations
}

func canceledContexts(tokens []goToken, testVar string) []goToken {
	var found []goToken
	for i := range tokens {
		if !matchTokens(tokens[i:], testVar, ".", "Context", "(", ")") {
			continue
		}
		if i >= 2 && matchTokens(tokens[i-2:], "WithoutCancel", "(") && tokenText(tokens, i+5) == ")" {
			continue
		}
		found = append(found, tokens[i])
	}
	return found
}

func matchTokens(tokens []goToken, want ...string) bool {
	for i, text := range want {
		if tokenText(tokens, i) != text {
			return false
		}
	}
	return true
}

func Test_collectCanceledCleanups(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Cleanup の中の t.Context() を、書き方によらず行番号つきで挙げる", func(t *testing.T) {
			t.Parallel()

			cleanups, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() { stop(t.Context()) })",
				"tb.Cleanup(func() {",
				"\tctx, cancel := context.WithTimeout(tb.Context(), time.Second)",
				"\tdefer cancel()",
				"\tstop(ctx)",
				"})",
				"s.t.Cleanup(func() { stop(s.t.Context()) })",
				"t.Cleanup(stopper(t.Context()))",
				"test.Cleanup(func() { stop(test.Context()) })",
			), "a_test.go")

			assert.Equal(t, 5, cleanups)
			assert.Equal(t, []string{
				"a_test.go:1: Cleanup の中の t.Context(): t.Cleanup(func() { stop(t.Context()) })",
				"a_test.go:3: Cleanup の中の t.Context(): ctx, cancel := context.WithTimeout(tb.Context(), time.Second)",
				"a_test.go:7: Cleanup の中の t.Context(): s.t.Cleanup(func() { stop(s.t.Context()) })",
				"a_test.go:8: Cleanup の中の t.Context(): t.Cleanup(stopper(t.Context()))",
				"a_test.go:9: Cleanup の中の t.Context(): test.Cleanup(func() { stop(test.Context()) })",
			}, got)
		})

		t.Run("WithoutCancel が直接包まない t.Context() は挙げる", func(t *testing.T) {
			t.Parallel()

			_, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() {",
				"\tstop(context.WithoutCancel(t.Context()))",
				"\tstop(t.Context())",
				"\tstop(context.WithoutCancel(derive(t.Context())))",
				"})",
			), "a_test.go")

			assert.Equal(t, []string{
				"a_test.go:3: Cleanup の中の t.Context(): stop(t.Context())",
				"a_test.go:4: Cleanup の中の t.Context(): stop(context.WithoutCancel(derive(t.Context())))",
			}, got)
		})

		t.Run("Cleanup の中の Cleanup は、1 度だけ挙げる", func(t *testing.T) {
			t.Parallel()

			_, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() { t.Cleanup(func() { stop(t.Context()) }) })",
			), "a_test.go")

			assert.Len(t, got, 1)
		})

		t.Run("取り消されない context と、Cleanup の外の t.Context() は挙げない", func(t *testing.T) {
			t.Parallel()

			cleanups, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() { stop(context.WithoutCancel(t.Context())) })",
				"t.Cleanup(func() { stop(context.Background()) })",
				"t.Cleanup(func() { stop(req.Context()) })",
				"child.Cleanup(func() { stop(t.Context()) })",
				"ctx := t.Context()",
				"t.Cleanup(func() { stop(ctx) })",
				"start(t.Context())",
			), "a_test.go")

			assert.Equal(t, 5, cleanups)
			assert.Empty(t, got)
		})

		t.Run("文字列とコメントの中は読まない", func(t *testing.T) {
			t.Parallel()

			cleanups, got := collectCanceledCleanups(goSource(
				"// t.Cleanup(func() { stop(t.Context()) })",
				`s := "t.Cleanup(func() { stop(t.Context()) })"`,
			), "a_test.go")

			assert.Zero(t, cleanups)
			assert.Empty(t, got)
		})
	})
}

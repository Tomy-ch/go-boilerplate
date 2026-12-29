package architest

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCleanupDoesNotUseCanceledContext は、Cleanup へ渡す式が t.Context() を取り消されたまま使わないことを機械検証する。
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
		for _, tok := range canceledContexts(args) {
			violations = append(violations, describe(file, tok.line-1, lines[tok.line-1], "Cleanup の中の t.Context()"))
		}
		i += 1 + len(args)
	}
	return cleanups, violations
}

func canceledContexts(tokens []goToken) []goToken {
	var found []goToken
	for len(tokens) > 0 {
		if tokens[0].text == "WithoutCancel" && tokenText(tokens, 1) == "(" {
			tokens = skipGroup(tokens[1:], "(", ")")
			continue
		}
		if isTestVariable(tokens[0].text) && tokenText(tokens, 1) == "." &&
			tokenText(tokens, 2) == "Context" && tokenText(tokens, 3) == "(" {
			found = append(found, tokens[0])
		}
		tokens = tokens[1:]
	}
	return found
}

func isTestVariable(name string) bool {
	return name == "t" || name == "b" || name == "f" || name == "tb"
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
			), "a_test.go")

			assert.Equal(t, 4, cleanups)
			assert.Equal(t, []string{
				"a_test.go:1: Cleanup の中の t.Context(): t.Cleanup(func() { stop(t.Context()) })",
				"a_test.go:3: Cleanup の中の t.Context(): ctx, cancel := context.WithTimeout(tb.Context(), time.Second)",
				"a_test.go:7: Cleanup の中の t.Context(): s.t.Cleanup(func() { stop(s.t.Context()) })",
				"a_test.go:8: Cleanup の中の t.Context(): t.Cleanup(stopper(t.Context()))",
			}, got)
		})

		t.Run("WithoutCancel で包んだ後の t.Context() も挙げる", func(t *testing.T) {
			t.Parallel()

			_, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() { stop(context.WithoutCancel(t.Context()), t.Context()) })",
			), "a_test.go")

			assert.Len(t, got, 1)
		})

		t.Run("Cleanup の中の Cleanup は、1 度だけ挙げる", func(t *testing.T) {
			t.Parallel()

			_, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() { t.Cleanup(func() { stop(t.Context()) }) })",
			), "a_test.go")

			assert.Len(t, got, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消されない context と、Cleanup の外の t.Context() は挙げない", func(t *testing.T) {
			t.Parallel()

			cleanups, got := collectCanceledCleanups(goSource(
				"t.Cleanup(func() { stop(context.WithoutCancel(t.Context())) })",
				"t.Cleanup(func() { stop(context.Background()) })",
				"t.Cleanup(func() { stop(req.Context()) })",
				"start(t.Context())",
				"t.Cleanup(stop)",
				"start(t.Context())",
			), "a_test.go")

			assert.Equal(t, 4, cleanups)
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

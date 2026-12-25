package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_graphFreshness(t *testing.T) {
	t.Parallel()
	head, graph := strings.Repeat("a", 40), strings.Repeat("b", 40)
	current := resolveTestStep{argv: []string{"git", "rev-parse", "--verify", "HEAD"}, out: head + "\n"}
	ancestry := func(ancestor, descendant string, err error) resolveTestStep {
		return resolveTestStep{argv: []string{"git", "merge-base", "--is-ancestor", ancestor, descendant}, err: err}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("同じコミットなら一致を返す", func(t *testing.T) {
			t.Parallel()
			gotHead, got := graphFreshness(resolveTestRunner(t, current), head)
			assert.Equal(t, head, gotHead)
			assert.Equal(t, "一致", got)
		})
		t.Run("グラフの生成元がHEADの祖先なら古いを返す", func(t *testing.T) {
			t.Parallel()
			_, got := graphFreshness(resolveTestRunner(t, current, ancestry(graph, head, nil)), graph)
			assert.Equal(t, "古い", got)
		})
		t.Run("グラフの生成元がHEADの子孫なら先行を返す", func(t *testing.T) {
			t.Parallel()
			run := resolveTestRunner(t, current, ancestry(graph, head, exitError(t, 1)), ancestry(head, graph, nil))
			_, got := graphFreshness(run, graph)
			assert.Equal(t, "先行", got)
		})
		t.Run("どちらも祖先でなければ分岐を返す", func(t *testing.T) {
			t.Parallel()
			run := resolveTestRunner(t, current, ancestry(graph, head, exitError(t, 1)), ancestry(head, graph, exitError(t, 1)))
			_, got := graphFreshness(run, graph)
			assert.Equal(t, "分岐", got)
		})
		t.Run("手元に無いコミットなら分岐とせず不明を返す", func(t *testing.T) {
			t.Parallel()
			_, got := graphFreshness(resolveTestRunner(t, current, ancestry(graph, head, exitError(t, 128))), graph)
			assert.Equal(t, "不明", got)
		})
		t.Run("逆向きの照合に失敗すれば分岐とせず不明を返す", func(t *testing.T) {
			t.Parallel()
			run := resolveTestRunner(t, current, ancestry(graph, head, exitError(t, 1)), ancestry(head, graph, exitError(t, 128)))
			_, got := graphFreshness(run, graph)
			assert.Equal(t, "不明", got)
		})
		t.Run("HEADを読めなければ比較先も不明とする", func(t *testing.T) {
			t.Parallel()
			step := current
			step.out, step.err = "fatal", errResolveTestCommand
			gotHead, got := graphFreshness(resolveTestRunner(t, step), graph)
			assert.Equal(t, "不明", gotHead)
			assert.Equal(t, "不明", got)
		})
		t.Run("グラフの生成元がコミットでなければ履歴を照合せず不明を返す", func(t *testing.T) {
			t.Parallel()
			_, got := graphFreshness(resolveTestRunner(t, current), "")
			assert.Equal(t, "不明", got)
		})
	})
}

func Test_isAncestor(t *testing.T) {
	t.Parallel()
	ancestry := func(err error) resolveTestStep {
		return resolveTestStep{argv: []string{"git", "merge-base", "--is-ancestor", "old", "new"}, err: err}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("祖先なら確定した真を返す", func(t *testing.T) {
			t.Parallel()
			ancestor, known := isAncestor(resolveTestRunner(t, ancestry(nil)), "old", "new")
			assert.True(t, ancestor)
			assert.True(t, known)
		})
		t.Run("終了コード1なら祖先でないと確定する", func(t *testing.T) {
			t.Parallel()
			ancestor, known := isAncestor(resolveTestRunner(t, ancestry(exitError(t, 1))), "old", "new")
			assert.False(t, ancestor)
			assert.True(t, known)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ほかの終了コードなら確定しない", func(t *testing.T) {
			t.Parallel()
			_, known := isAncestor(resolveTestRunner(t, ancestry(exitError(t, 128))), "old", "new")
			require.False(t, known)
		})
		t.Run("起動できなければ確定しない", func(t *testing.T) {
			t.Parallel()
			_, known := isAncestor(resolveTestRunner(t, ancestry(errResolveTestCommand)), "old", "new")
			require.False(t, known)
		})
	})
}

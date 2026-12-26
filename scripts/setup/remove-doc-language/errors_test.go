package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_planError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した文をそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "文", (&planError{reason: errUnresolvedProse, message: "文"}).Error())
		})
	})
}

func Test_planError_Unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("止めた理由を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, errStaleReplacement, (&planError{reason: errStaleReplacement}).Unwrap())
		})
	})
}

func Test_unresolvedError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件数と直し方の後に、場所と行を 1 件ずつ挙げる", func(t *testing.T) {
			t.Parallel()

			err := unresolvedError([]prose{{file: "a.md", line: 3, text: "  文 "}, {file: "b.md", line: 1, text: "別の文"}})

			require.ErrorIs(t, err, errUnresolvedProse)
			require.EqualError(t, err, "対訳規約を説明している散文が 2 件あり、機械的には畳めません。\n"+
				"撤去を中止しました（1 ファイルも書き換えていません）。\n\n"+
				"それぞれの箇所へ doc-pair マーカーを入れるか、manifest.go の\n"+
				"declaredLines へ完全一致で宣言してから再実行してください。\n\n"+
				"  a.md:3  文\n  b.md:1  別の文")
		})
	})
}

func Test_staleError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件数と直し方の後に、宣言を 1 件ずつ挙げる", func(t *testing.T) {
			t.Parallel()

			err := staleError([]replacement{{file: "a.md", from: "無い文"}})

			require.ErrorIs(t, err, errStaleReplacement)
			require.EqualError(t, err, "差し替えの宣言 1 件が本文に当たりません。\n"+
				"撤去を中止しました（1 ファイルも書き換えていません）。\n\n"+
				"manifest.go の docReplacements を本文に合わせて直してください。\n"+
				"空振りのまま進めると、差し替えたつもりの記述がそのまま作成先へ残ります。\n\n"+
				"  a.md: 無い文")
		})
	})
}

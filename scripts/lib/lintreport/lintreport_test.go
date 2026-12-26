package lintreport_test

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/lintreport"
)

var errWrite = xerrors.New("書けません")

// brokenWriter は、必ず失敗する書き込み先。
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errWrite }

func Test_Format(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反をファイル見出しと行番号付きで並べる", func(t *testing.T) {
			t.Parallel()

			got := lintreport.Format([]lintreport.Finding{{File: "a.yaml", Line: 3, Message: "壊れています"}})

			assert.Equal(t, "  a.yaml\n    :3  壊れています", got)
		})

		t.Run("同じファイルの違反は見出しを繰り返さない", func(t *testing.T) {
			t.Parallel()

			got := lintreport.Format([]lintreport.Finding{
				{File: "a.yaml", Line: 3, Message: "一つ目"},
				{File: "a.yaml", Line: 9, Message: "二つ目"},
			})

			assert.Equal(t, "  a.yaml\n    :3  一つ目\n    :9  二つ目", got)
		})

		t.Run("ファイルが変わるところへ空行を挟む", func(t *testing.T) {
			t.Parallel()

			got := lintreport.Format([]lintreport.Finding{
				{File: "a.yaml", Line: 3, Message: "一つ目"},
				{File: "b.yaml", Line: 1, Message: "二つ目"},
			})

			assert.Equal(t, "  a.yaml\n    :3  一つ目\n\n  b.yaml\n    :1  二つ目", got)
		})

		t.Run("渡された順を並べ替えない", func(t *testing.T) {
			t.Parallel()

			got := lintreport.Format([]lintreport.Finding{
				{File: "b.yaml", Line: 1, Message: "先"},
				{File: "a.yaml", Line: 1, Message: "後"},
			})

			assert.Equal(t, "  b.yaml\n    :1  先\n\n  a.yaml\n    :1  後", got)
		})

		t.Run("同じファイルが離れて現れたら見出しを二度出す", func(t *testing.T) {
			t.Parallel()

			got := lintreport.Format([]lintreport.Finding{
				{File: "a.yaml", Line: 1, Message: "一つ目"},
				{File: "b.yaml", Line: 1, Message: "二つ目"},
				{File: "a.yaml", Line: 2, Message: "三つ目"},
			})

			assert.Equal(t, 2, strings.Count(got, "  a.yaml\n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反が無ければ空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, lintreport.Format(nil))
		})
	})
}

func Test_Printf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書式を当てて書く", func(t *testing.T) {
			t.Parallel()

			var out strings.Builder
			err := lintreport.Printf(&out, "%s: %d 件\n", "lint", 2)

			require.NoError(t, err)
			assert.Equal(t, "lint: 2 件\n", out.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けなければ黙って成功にせず失敗を返す", func(t *testing.T) {
			t.Parallel()

			err := lintreport.Printf(brokenWriter{}, "x")

			require.ErrorIs(t, err, errWrite)
		})
	})
}

func Test_Finish(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーが無ければ 0 を返し何も書かない", func(t *testing.T) {
			t.Parallel()

			var stderr strings.Builder
			code := lintreport.Finish(&stderr, "✘ lint: ", nil)

			assert.Equal(t, 0, code)
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反は 1 を返し、報告済みなので何も書かない", func(t *testing.T) {
			t.Parallel()

			var stderr strings.Builder
			code := lintreport.Finish(&stderr, "✘ lint: ", lintreport.ErrViolation)

			assert.Equal(t, 1, code)
			assert.Empty(t, stderr.String())
		})

		t.Run("検査できなかったときは 2 を返し、理由を書く", func(t *testing.T) {
			t.Parallel()

			var stderr strings.Builder
			code := lintreport.Finish(&stderr, "✘ lint: ", io.ErrUnexpectedEOF)

			assert.Equal(t, 2, code)
			assert.Equal(t, "✘ lint: unexpected EOF\n", stderr.String())
		})

		t.Run("理由を書けなくても成功にしない", func(t *testing.T) {
			t.Parallel()

			code := lintreport.Finish(brokenWriter{}, "✘ lint: ", io.ErrUnexpectedEOF)

			assert.Equal(t, 2, code)
		})
	})
}

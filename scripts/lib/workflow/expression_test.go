package workflow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_ExpressionCode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式の外を、同じ長さの空白にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "      a     ", ExpressionCode("x ${{a}} y"))
		})

		t.Run("式の中の文字列を空白にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"f(", ",", "b)"}, strings.Fields(ExpressionCode("${{ f( 'a' , b) }}")))
		})

		t.Run("文字列の中の }} で式を閉じない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a"}, strings.Fields(ExpressionCode("${{ '}}' a }}")))
		})

		t.Run("'' を文字列の中の引用符として読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a"}, strings.Fields(ExpressionCode("${{ 'it''s }}' a }}")))
		})

		t.Run("式が複数あれば、すべて残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b"}, strings.Fields(ExpressionCode("${{ a }} x ${{ b }}")))
		})

		t.Run("閉じていない式を、末尾まで読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a"}, strings.Fields(ExpressionCode("${{ a")))
		})

		t.Run("式が無ければ、何も残さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, strings.TrimSpace(ExpressionCode("a }} b")))
		})
	})
}

func Test_ConditionCode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("${{ }} の無い値を、全体が式として読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "==", "b"}, strings.Fields(ConditionCode("a == 'x' b")))
		})

		t.Run("${{ }} があれば、その中だけを読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a"}, strings.Fields(ConditionCode("${{ a }} b")))
		})
	})
}

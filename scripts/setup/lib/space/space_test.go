package space

import (
	"regexp"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

func Test_Is(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ASCII の空白・全角の空白・BOM・行区切りを空白とみなす", func(t *testing.T) {
			t.Parallel()

			for _, r := range "\t\n\v\f\r \u00a0\u3000\u2028\u2029\ufeff" {
				assert.True(t, Is(r), "%U", r)
			}
		})

		t.Run("文字クラスと同じ文字を空白とみなす", func(t *testing.T) {
			t.Parallel()

			class := regexp.MustCompile("^" + Class + "$")

			var differing []rune

			for r := rune(0); r <= unicode.MaxRune; r++ {
				// サロゲートは文字列にすると U+FFFD になり、文字クラスと比べられない。
				if !unicode.Is(unicode.Cs, r) && Is(r) != class.MatchString(string(r)) {
					differing = append(differing, r)
				}
			}

			assert.Empty(t, differing)
		})

		t.Run("文字と、幅の無い文字は空白とみなさない", func(t *testing.T) {
			t.Parallel()

			for _, r := range "a#\u200b\u0085" {
				assert.False(t, Is(r), "%U", r)
			}
		})
	})
}

func Test_Trim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両端の空白だけを落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a b", Trim("\ufeff\u3000 a b\t\r\n"))
		})
	})
}

func Test_TrimRight(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾の空白だけを落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "\u3000 a b", TrimRight("\u3000 a b\u3000\r"))
		})
	})
}

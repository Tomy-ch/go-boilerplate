package reading

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_isSpace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ASCIIの空白、全角の空白、行の区切り、BOMを空白とする", func(t *testing.T) {
			t.Parallel()

			for _, r := range "\t\n\v\f\r \u00a0\u1680\u2000\u200a\u2028\u2029\u202f\u205f\u3000\ufeff" {
				assert.True(t, isSpace(r), "%U", r)
			}
		})

		t.Run("正規表現で使う空白の一覧と、同じ文字を指す", func(t *testing.T) {
			t.Parallel()

			class := regexp.MustCompile("^[" + spaces + "]$")

			for r := range rune(0x10000) {
				if r < 0xD800 || r > 0xDFFF {
					require.Equal(t, class.MatchString(string(r)), isSpace(r), "%U", r)
				}
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字と、空白に見えるだけの文字を空白としない", func(t *testing.T) {
			t.Parallel()

			for _, r := range "a_あ\u0085\u200b\u180e" {
				assert.False(t, isSpace(r), "%U", r)
			}
		})
	})
}

func Test_trim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両端の空白だけを除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "あ い", trim("\u3000\n あ い \ufeff\t"))
		})
	})
}

func Test_units(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("BMPの文字は変えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "aあ\u3000", units("aあ\u3000"))
		})

		t.Run("BMPの外の文字は、2文字に数える", func(t *testing.T) {
			t.Parallel()

			got := []rune(units("a😀"))

			assert.Len(t, got, 3)
			assert.NotContains(t, string(got), "\ufffd")
		})
	})
}

func Test_foldASCII(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英字の大文字と小文字を区別せずに当たる", func(t *testing.T) {
			t.Parallel()
			assert.Regexp(t, "^"+foldASCII("api_key")+"$", "aPi_KeY")
		})

		t.Run("同じ文字に見えるASCIIでない文字には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.NotRegexp(t, "^"+foldASCII("sk")+"$", "\u017f\u212a")
		})
	})
}

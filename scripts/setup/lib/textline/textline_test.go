package textline

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_Contains(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの行の区切りでも、同じ行を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Contains("a\nb\nc", "b"))
			assert.True(t, Contains("a\r\nb\r\nc", "b"))
			assert.True(t, Contains("a\rb\rc", "b"))
			assert.True(t, Contains("a\u2028b\u2029c", "b"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の一部だけが同じなら見つけない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, Contains("ab\nbc\n", "b"))
		})
	})
}

func Test_First(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("prefix で始まる最初の行を、行の区切りを除いて返す", func(t *testing.T) {
			t.Parallel()

			for _, terminator := range []string{"\n", "\r\n", "\r", "\u2028", "\u2029"} {
				got, found := First("a"+terminator+"# b"+terminator+"# c", "# ")
				assert.True(t, found)
				assert.Equal(t, "# b", got)
			}
		})

		t.Run("改行で終わらない最後の行も返す", func(t *testing.T) {
			t.Parallel()

			got, found := First("a\n# b", "# ")
			assert.True(t, found)
			assert.Equal(t, "# b", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の途中の一致は返さない", func(t *testing.T) {
			t.Parallel()

			got, found := First("MOCK_APP_NAME=mock\n", "APP_NAME=")
			assert.False(t, found)
			assert.Empty(t, got)
		})
	})
}

func Test_locate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の先頭と、区切りの前の位置を返す", func(t *testing.T) {
			t.Parallel()

			got, found := locate("a\r\n# b\r\n", "# ")
			assert.True(t, found)
			assert.Equal(t, span{start: 3, end: 6}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無ければ、空の位置を返す", func(t *testing.T) {
			t.Parallel()

			got, found := locate("a\nb", "# ")
			assert.False(t, found)
			assert.Equal(t, span{}, got)
		})
	})
}

func Test_Replace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("prefix で始まる行だけを差し替える", func(t *testing.T) {
			t.Parallel()

			got, found := Replace("DB_HOST=db\nAPP_NAME=old\nDB_PORT=5432\n", Line{Prefix: "APP_NAME=", Text: "APP_NAME=new"})
			assert.True(t, found)
			assert.Equal(t, "DB_HOST=db\nAPP_NAME=new\nDB_PORT=5432\n", got)
		})

		t.Run("最初の行と、改行で終わらない最後の行も差し替える", func(t *testing.T) {
			t.Parallel()

			got, found := Replace("# old", Line{Prefix: "# ", Text: "# new"})
			assert.True(t, found)
			assert.Equal(t, "# new", got)
		})

		t.Run("2 つ目以降の一致は変えない", func(t *testing.T) {
			t.Parallel()

			got, _ := Replace("# a\n# b\n", Line{Prefix: "# ", Text: "# c"})
			assert.Equal(t, "# c\n# b\n", got)
		})

		t.Run("行の終わりの CR を残す", func(t *testing.T) {
			t.Parallel()

			got, _ := Replace("# a\r\nb\r\n", Line{Prefix: "# ", Text: "# c"})
			assert.Equal(t, "# c\r\nb\r\n", got)
		})

		t.Run("LF のほかの行の区切りの後ろも、行の先頭とみなす", func(t *testing.T) {
			t.Parallel()

			for _, terminator := range []string{"\r", "\u2028", "\u2029"} {
				got, _ := Replace("a"+terminator+"# b"+terminator+"# c", Line{Prefix: "# ", Text: "# d"})
				assert.Equal(t, "a"+terminator+"# d"+terminator+"# c", got)
			}
		})

		t.Run("置換の記号に見える値をそのまま書く", func(t *testing.T) {
			t.Parallel()

			got, _ := Replace("# a\n", Line{Prefix: "# ", Text: "# $&${1}$1"})
			assert.Equal(t, "# $&${1}$1\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の途中の一致は差し替えない", func(t *testing.T) {
			t.Parallel()

			got, found := Replace("MOCK_APP_NAME=mock\n", Line{Prefix: "APP_NAME=", Text: "APP_NAME=new"})
			assert.False(t, found)
			assert.Equal(t, "MOCK_APP_NAME=mock\n", got)
		})
	})
}

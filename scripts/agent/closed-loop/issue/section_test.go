package issue

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHeading(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しの前後の空白を除いて返す", func(t *testing.T) {
			t.Parallel()

			got, ok := Heading("##  Outcome　\r")

			assert.True(t, ok)
			assert.Equal(t, "Outcome", got)
		})

		t.Run("空白の無い見出しも読む", func(t *testing.T) {
			t.Parallel()

			got, ok := Heading("##Outcome")

			assert.True(t, ok)
			assert.Equal(t, "Outcome", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サブ見出しは見出しとみなさない", func(t *testing.T) {
			t.Parallel()

			_, ok := Heading("### 補足")

			assert.False(t, ok)
		})

		t.Run("見出しの文が無ければ見出しとみなさない", func(t *testing.T) {
			t.Parallel()

			_, ok := Heading("## ")

			assert.False(t, ok)
		})

		t.Run("ふつうの行は見出しとみなさない", func(t *testing.T) {
			t.Parallel()

			_, ok := Heading("本文")

			assert.False(t, ok)
		})
	})
}

func TestParseSections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しごとに本文を切り分ける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[string]string{"Outcome": "実装した", "Friction": "遅かった"},
				ParseSections("## Outcome\n実装した\n\n## Friction\n遅かった\n"))
		})

		t.Run("複数行の節を改行ごと保ち、行末の空白は落とす", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[string]string{"Outcome": "1 行目\n2 行目"}, ParseSections("## Outcome\n1 行目  \n2 行目\n"))
		})

		t.Run("最初の見出しより前の行は節に入れない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, ParseSections(blockOf("tool_calls: 3")))
		})

		t.Run("節の中のサブ見出しは本文として残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, map[string]string{"Evidence": "前半\n### 補足\n後半", "Outcome": "ok"},
				ParseSections("## Evidence\n前半\n### 補足\n後半\n## Outcome\nok\n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない見出しの本文は捨てる", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, ParseSections("## Nonsense\n拾わない\n"))
		})

		t.Run("空の節は返さない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[string]string{"Friction": "ある"}, ParseSections("## Outcome\n\n## Friction\nある\n"))
		})

		t.Run("見出しが崩れても、次の節を巻き込まない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[string]string{"Outcome": "A", "Friction": "B"}, ParseSections("## outcome\nA\n##Friction\nB\n"))
		})

		t.Run("節が1つも無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, ParseSections("見出しのない本文"))
		})
	})
}

func Test_canonicalName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("大文字と小文字の違いを正準の名前に寄せる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Improvement, canonicalName("suggested improvement"))
		})

		t.Run("名前の並びはOutcomeから始まりEvidenceで終わり、重ならない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "Outcome", SectionNames[0])
			assert.Equal(t, "Evidence", SectionNames[len(SectionNames)-1])
			assert.Len(t, slices.Compact(slices.Sorted(slices.Values(SectionNames))), len(SectionNames))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない見出しは空文字を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, canonicalName("Nonsense"))
		})
	})
}

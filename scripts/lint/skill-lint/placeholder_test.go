package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_hasWildcard(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場所の印と星を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasWildcard("a/<name>"))
			assert.True(t, hasWildcard("a/*.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の無いパスを見分ける", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasWildcard("a/b.go"))
		})
	})
}

func Test_expandBraces(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数の波括弧を総当たりで広げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a-x", "a-y", "b-x", "b-y"}, expandBraces("{a,b}-{x,y}"))
		})

		t.Run("波括弧が無ければ、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"go-lint"}, expandBraces("go-lint"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じない波括弧を広げない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a{b,c"}, expandBraces("a{b,c"))
		})
	})
}

func Test_literalParentDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の印を含む段の手前を返す", func(t *testing.T) {
			t.Parallel()

			parent, ok := literalParentDir("internal/domain/x<aggregate>/<aggregate>_domain.go")
			assert.True(t, ok)
			assert.Equal(t, "internal/domain", parent)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の段に印があるものと、印の無いものには、親が無いと返す", func(t *testing.T) {
			t.Parallel()

			_, leading := literalParentDir("<layer>/domain/x.go")
			_, literal := literalParentDir("internal/domain/user/error.go")
			assert.False(t, leading)
			assert.False(t, literal)
		})
	})
}

func Test_placeholderPattern(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の印を 1 段ぶんの穴として扱う", func(t *testing.T) {
			t.Parallel()

			pattern := placeholderPattern("internal/domain/<name>", withinSegment)
			assert.True(t, pattern.MatchString("internal/domain/user"))
			assert.False(t, pattern.MatchString("internal/domain/user/sub"))
			assert.False(t, pattern.MatchString("internal/domain/"))
		})

		t.Run("2 つの星を、0 段以上の階層として扱う", func(t *testing.T) {
			t.Parallel()

			pattern := placeholderPattern("internal/**/README.md", withinSegment)
			assert.True(t, pattern.MatchString("internal/README.md"))
			assert.True(t, pattern.MatchString("internal/domain/user/README.md"))
		})

		t.Run("末尾の 2 つの星を、その下のすべてとして扱う", func(t *testing.T) {
			t.Parallel()

			pattern := placeholderPattern("docs/portal/**", withinSegment)
			assert.True(t, pattern.MatchString("docs/portal/guides/a.md"))
			assert.False(t, pattern.MatchString("docs/rules.md"))
		})

		t.Run("1 つの星は段をまたがない", func(t *testing.T) {
			t.Parallel()

			pattern := placeholderPattern("pkg/*.go", withinSegment)
			assert.True(t, pattern.MatchString("pkg/a.go"))
			assert.False(t, pattern.MatchString("pkg/a/b.go"))
		})

		t.Run("段の区切りを持たない名前では、印がどの文字にも当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, placeholderPattern("gen-*-oapi", acrossSegments).MatchString("gen-a/b-oapi"))
			assert.True(t, placeholderPattern("db-<name>", acrossSegments).MatchString("db-a/b"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正規表現の記号を字面として扱う", func(t *testing.T) {
			t.Parallel()

			assert.False(t, placeholderPattern("docs/adr/0001.md", withinSegment).MatchString("docs/adr/0001Xmd"))
		})

		t.Run("段をまたぐ印も、行の区切りの文字には当てない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, placeholderPattern("docs/**", withinSegment).MatchString("docs/a\u2028b.md"))
			assert.False(t, placeholderPattern("gen-*", acrossSegments).MatchString("gen-a\rb"))
			assert.False(t, placeholderPattern("gen-<name>", acrossSegments).MatchString("gen-\u2029"))
		})

		t.Run("閉じない印を字面として扱う", func(t *testing.T) {
			t.Parallel()

			pattern := placeholderPattern("docs/a<b.md", withinSegment)
			assert.True(t, pattern.MatchString("docs/a<b.md"))
			assert.False(t, pattern.MatchString("docs/axb.md"))
		})
	})
}

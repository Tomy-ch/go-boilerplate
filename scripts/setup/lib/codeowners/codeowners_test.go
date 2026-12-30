package codeowners

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_Parse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有者の前と、所有者と、行末のコメントに分ける", func(t *testing.T) {
			t.Parallel()

			rule, kind := Parse("*.go \t@a owner@example.com  # 供給網")
			assert.Equal(t, Owned, kind)
			assert.Equal(t, Rule{Head: "*.go \t", Owners: []string{"@a", "owner@example.com"}, Tail: "  # 供給網"}, rule)
		})

		t.Run("行頭の空白と、空白をエスケープしたパターンを、所有者の前に含める", func(t *testing.T) {
			t.Parallel()

			for _, head := range []string{"  * ", `foo\ bar.txt `, `foo\\ `} {
				rule, kind := Parse(head + "@a")
				assert.Equal(t, Owned, kind, head)
				assert.Equal(t, Rule{Head: head, Owners: []string{"@a"}}, rule, head)
			}
		})

		t.Run("空白に続かない # は、所有者の一部として読む", func(t *testing.T) {
			t.Parallel()

			rule, kind := Parse("* foo#bar@example.com @a#b #c@d")
			assert.Equal(t, Owned, kind)
			assert.Equal(t, Rule{Head: "* ", Owners: []string{"foo#bar@example.com", "@a#b"}, Tail: " #c@d"}, rule)
		})

		t.Run("空行、コメント、所有者を持たないパターンは、所有者の無い行とする", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{
				"", " \t", "\u00a0", "# * @a", "  # * @a", "/vendor/", "/vendor/  ",
				"/docs # * @a", `/my\ docs`, `/my\ docs # @a`, "/a#b",
			} {
				rule, kind := Parse(line)
				assert.Equal(t, Unowned, kind, line)
				assert.Equal(t, Rule{}, rule, line)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有者の形をしていない語がある行は、読み取れない行とする", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{"* team", "* @a team", "* team @a", "[My Team]", `foo\\ bar @a`, "/a#b c", "*\u00a0@a"} {
				rule, kind := Parse(line)
				assert.Equal(t, Unreadable, kind, line)
				assert.Equal(t, Rule{}, rule, line)
			}
		})
	})
}

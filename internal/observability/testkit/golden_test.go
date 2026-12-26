package testkit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestExpandModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全ての印をモジュール名へ展開し、ほかの内容は変えない", func(t *testing.T) {
			t.Parallel()

			got := ExpandModule("scope <module>/a\nscope <module>/b\nvalue=<measured>\n")

			assert.Equal(t, "scope go-boilerplate/a\nscope go-boilerplate/b\nvalue=<measured>\n", got)
		})
	})
}

package module

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/fx"
)

func Test_provideGroup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ型を別のグループへ登録しても混ざらない", func(t *testing.T) {
			t.Parallel()

			opts := fx.Options(
				provideGroup("a", func() string { return "a1" }, func() string { return "a2" }),
				provideGroup("b", func() string { return "b1" }),
			)

			assert.ElementsMatch(t, []string{"a1", "a2"}, collectGroup[string](t, `group:"a"`, opts))
			assert.Equal(t, []string{"b1"}, collectGroup[string](t, `group:"b"`, opts))
		})
	})
}

package command

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わった後に子の出力を待つ時間を 5 秒までにする", func(t *testing.T) {
			t.Parallel()

			cmd := New(t.Context(), "git", "status")

			assert.Equal(t, []string{"git", "status"}, cmd.Args)
			assert.Equal(t, 5*time.Second, cmd.WaitDelay)
		})
	})
}

package command

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctx が終わっていれば、コマンドを始めない", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, New(ctx, "git", "status").Start(), context.Canceled)
		})
	})
}

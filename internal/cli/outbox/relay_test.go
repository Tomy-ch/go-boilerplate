package outbox_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	outboxcli "go-boilerplate/internal/cli/outbox"
	"go-boilerplate/internal/cli/stopgrace"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunRelay(t *testing.T) {
	t.Parallel()

	const grace = 65 * time.Second

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("稼働中のシグナルから数えた猶予で、グレースフルに停止する", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())
				time.AfterFunc(time.Hour, signal)

				var remaining time.Duration
				stop := func(stopCtx context.Context) error {
					deadline, _ := stopCtx.Deadline()
					remaining = time.Until(deadline)

					return stopCtx.Err()
				}

				require.NoError(t, outboxcli.RunRelay(ctx, stopgrace.New(grace), func(context.Context) error { return nil }, stop))
				assert.Equal(t, grace, remaining)
			})
		})

		t.Run("起動の途中のシグナルでは起動を打ち切らず、停止には残りの猶予だけを渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, signal := context.WithCancel(t.Context())

				var remaining time.Duration
				start := func(startCtx context.Context) error {
					signal()
					time.Sleep(10 * time.Second)

					return startCtx.Err()
				}
				stop := func(stopCtx context.Context) error {
					deadline, _ := stopCtx.Deadline()
					remaining = time.Until(deadline)

					return nil
				}

				require.NoError(t, outboxcli.RunRelay(ctx, stopgrace.New(grace), start, stop))
				assert.Equal(t, grace-10*time.Second, remaining)
			})
		})

		t.Run("停止の求めで起動をやめて片付いていれば、stopApp を呼ばずに nil を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// 起動をやめた後も待ち続ける作りに戻ったときに、止まったままにせず失敗させる。
				ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
				defer cancel()

				stopGrace, stopped := stopgrace.New(grace), false
				start := func(context.Context) error { stopGrace.Begin(); return stopGrace.StopRequested() }
				stop := func(context.Context) error { stopped = true; return nil }

				require.NoError(t, outboxcli.RunRelay(ctx, stopGrace, start, stop))
				assert.False(t, stopped)
				assert.NoError(t, ctx.Err())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の前に ctx が終わっていれば、起動も停止もせずにその理由を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			calls := 0
			count := func(context.Context) error { calls++; return nil }

			require.ErrorIs(t, outboxcli.RunRelay(ctx, stopgrace.New(grace), count, count), context.Canceled)
			assert.Zero(t, calls)
		})

		t.Run("起動失敗時は停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("start failed")
			stopped := false
			start := func(context.Context) error { return wantErr }
			stop := func(context.Context) error { stopped = true; return nil }

			require.ErrorIs(t, outboxcli.RunRelay(t.Context(), stopgrace.New(grace), start, stop), wantErr)
			assert.False(t, stopped)
		})

		t.Run("停止に失敗すると、停止のエラーを返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("stop failed")
			ctx, cancel := context.WithCancel(t.Context())
			start := func(context.Context) error { cancel(); return nil }
			stop := func(context.Context) error { return wantErr }

			require.ErrorIs(t, outboxcli.RunRelay(ctx, stopgrace.New(grace), start, stop), wantErr)
		})
	})
}

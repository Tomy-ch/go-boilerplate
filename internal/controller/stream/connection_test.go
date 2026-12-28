package stream

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/controller/stream/gen"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

func Test_newConnection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("索引に使う値を保持し buffer を replay の 1 ページ分だけ持つ", func(t *testing.T) {
			t.Parallel()

			conn := newConnection(7, StreamRequest{Subject: "subject-1", Destination: "stream-1", IssuedAt: grantIssuedAt, Cursor: 5})

			assert.Equal(t, uint64(7), conn.id)
			assert.Equal(t, "subject-1", conn.subject)
			assert.Equal(t, rt.StreamID("stream-1"), conn.stream)
			assert.Equal(t, grantIssuedAt, conn.issuedAt)
			assert.Equal(t, connectionBuffer, cap(conn.events))
			conn.wake(5)
			assert.False(t, conn.backlog.waiting(), "client が既に持つ位置の通知は待たせないこと")
		})
	})
}

func Test_connection_closed(t *testing.T) {
	t.Parallel()

	conn := testConn()
	assert.False(t, conn.closed())

	conn.close(closeReasonClientGone)
	assert.True(t, conn.closed())
}

func Test_connection_close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("quit を閉じて理由を記録する", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonRevoked)

			<-conn.quit
			assert.Equal(t, closeReasonRevoked, conn.reason)
		})

		t.Run("2 回目以降の理由は記録されない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonRevoked)
			conn.close(closeReasonCanceled)

			assert.Equal(t, closeReasonRevoked, conn.reason, "最初に閉じると決めた理由が残ること")
		})
	})
}

func Test_connection_closeWith(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示を積んでから閉じ、理由を記録する", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.closeWith(stopControl(), closeReasonRevoked)

			<-conn.quit
			assert.Equal(t, closeReasonRevoked, conn.reason)
			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.STOP, got.Action)
		})

		t.Run("既に閉じている接続には何も積まず理由も変えない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.close(closeReasonCanceled)

			conn.closeWith(stopControl(), closeReasonRevoked)

			assert.Equal(t, closeReasonCanceled, conn.reason)
			_, ok := conn.takeControl()
			assert.False(t, ok)
		})
	})
}

func Test_connection_signalControl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示を 1 つ積む", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.signalControl(stopControl())

			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.STOP, got.Action)
		})

		t.Run("既に積まれていれば後から来た指示は捨てる", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.signalControl(stopControl())
			conn.signalControl(reconnectControl())

			got, ok := conn.takeControl()
			require.True(t, ok)
			assert.Equal(t, gen.STOP, got.Action, "先に積まれた指示が残ること")

			_, ok = conn.takeControl()
			assert.False(t, ok)
		})
	})
}

func Test_connection_takeControl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("積まれていなければ待たずに false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := testConn().takeControl()

			assert.False(t, ok)
		})
	})
}

func Test_connection_wake(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置を backlog へ加えて合図を送る", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.wake(9)

			assert.Equal(t, rt.Sequence(9), conn.backlog.take().upTo)
			select {
			case <-conn.signal:
			default:
				t.Fatal("合図が送られていない")
			}
		})

		t.Run("後戻りする通知は待っている位置を下げない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.wake(9)
			conn.wake(4)

			assert.Equal(t, rt.Sequence(9), conn.backlog.take().upTo)
		})

		t.Run("重複した通知は合図 1 つへ畳まれ、送信側は詰まらない", func(t *testing.T) {
			t.Parallel()

			conn := testConn()
			conn.wake(1)
			conn.wake(3)
			conn.wake(3)

			assert.Equal(t, rt.Sequence(3), conn.backlog.take().upTo, "batch を跨いだ通知が最大値へ畳まれること")

			// 合図は cap 1 で、溢れた分は捨てる。queue されると engine の loop が詰まる。
			select {
			case <-conn.signal:
			default:
				t.Fatal("合図が送られていない")
			}
			select {
			case <-conn.signal:
				t.Fatal("合図が queue されている")
			default:
			}
		})
	})
}

func Test_startTicker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sleeper が返るたびに tick を送る", func(t *testing.T) {
			t.Parallel()

			sleeper := newFakeSleeper()
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			ch := startTicker(ctx, sleeper, func() time.Duration { return heartbeatInterval })
			sleeper.tick(t, tickHeartbeat)

			select {
			case <-ch:
			case <-time.After(waitTimeout):
				t.Fatal("tick が届かなかった")
			}
		})

		t.Run("ctx が終わると tick は止まる", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			ch := startTicker(ctx, newFakeSleeper(), func() time.Duration { return heartbeatInterval })
			cancel()

			select {
			case <-ch:
				t.Fatal("ctx 終了後に tick が届いた")
			case <-time.After(50 * time.Millisecond):
			}
		})
	})
}

package stream

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

func Test_wakeupBatch_empty(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ゼロ値は空になる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, wakeupBatch{}.empty())
		})

		t.Run("位置を持てば空ではない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, wakeupBatch{upTo: 1}.empty())
		})
	})
}

func Test_wakeupBatch_merge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古いほうの時刻と先のほうの位置を、どちら向きでも残す", func(t *testing.T) {
			t.Parallel()

			older := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			first := wakeupBatch{upTo: 3, since: older}
			second := wakeupBatch{upTo: 5, since: older.Add(time.Second)}
			want := wakeupBatch{upTo: 5, since: older}

			assert.Equal(t, want, first.merge(second))
			assert.Equal(t, want, second.merge(first))
		})

		t.Run("片方が空なら、もう片方をそのまま返す", func(t *testing.T) {
			t.Parallel()

			batch := wakeupBatch{upTo: 3, since: time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)}

			assert.Equal(t, batch, batch.merge(wakeupBatch{}))
			assert.Equal(t, batch, wakeupBatch{}.merge(batch))
		})
	})
}

func Test_backlog_note(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通知が続いても、最初の時刻のまま最大の位置へ進む", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := backlog{}
				first := time.Now()
				b.note(4)
				time.Sleep(time.Second)
				b.note(6)
				b.note(5)

				assert.Equal(t, wakeupBatch{upTo: 6, since: first}, b.take())
			})
		})

		t.Run("既に読んだ位置の通知は加えず、次の通知の時刻から数える", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := backlog{read: 5}
				b.note(5)
				assert.False(t, b.waiting())
				time.Sleep(time.Second)
				b.note(6)

				assert.Equal(t, wakeupBatch{upTo: 6, since: time.Now()}, b.take())
			})
		})
	})
}

func Test_backlog_advance(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追いついた一群を捨てる", func(t *testing.T) {
			t.Parallel()

			b := backlog{}
			b.note(6)

			b.advance(6)

			assert.False(t, b.waiting())
		})

		t.Run("途中まで読んだだけなら、一群の時刻を動かさない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := backlog{}
				since := time.Now()
				b.note(6)
				time.Sleep(time.Second)

				b.advance(5)

				assert.Equal(t, wakeupBatch{upTo: 6, since: since}, b.take())
			})
		})
	})
}

func Test_backlog_take(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り出した後に届いた通知は、次の一群になる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := backlog{}
				b.note(4)
				assert.Equal(t, rt.Sequence(4), b.take().upTo)
				time.Sleep(time.Second)
				b.note(5)

				assert.Equal(t, wakeupBatch{upTo: 5, since: time.Now()}, b.take())
			})
		})

		t.Run("待っている一群が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			b := backlog{}

			assert.True(t, b.take().empty())
		})
	})
}

func Test_backlog_waiting(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読んでいない通知があれば true を返す", func(t *testing.T) {
			t.Parallel()

			b := backlog{read: 3}
			b.note(4)

			assert.True(t, b.waiting())
		})

		t.Run("取り出した後は false を返す", func(t *testing.T) {
			t.Parallel()

			b := backlog{}
			b.note(4)
			b.take()

			assert.False(t, b.waiting())
		})
	})
}

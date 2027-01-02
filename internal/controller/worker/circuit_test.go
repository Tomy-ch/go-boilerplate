package worker

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/backoff"
)

// halfOpenCircuit は、閾値 1 の circuit を Half-open にして試行を始め、received 件を記録して返します。
// 0 件なら、試行は取り消されています。
func halfOpenCircuit(t *testing.T, received int) (*circuit, *probeBatch) {
	t.Helper()
	c := newCircuit(1, backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2})
	c.onFailure(nil)
	c.toHalfOpen()
	p := c.beginProbe()
	require.NotNil(t, p)
	c.probeReceived(p, received)
	return c, p
}

func Test_newCircuit(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成直後は Closed で cooldown が未確定", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)

			assert.Equal(t, phaseClosed, c.phaseNow())
			assert.Zero(t, c.cooldown())
		})

		t.Run("引数の threshold と backoff をそのまま判定材料として保持する", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)

			assert.Equal(t, 2, c.threshold)
			assert.Equal(t, bo, c.backoff)
		})
	})
}

func Test_circuit_phaseNow(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Closed / Open / Half-open の遷移に追随して現在の状態を返す", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			assert.Equal(t, phaseClosed, c.phaseNow())

			c.onFailure(nil)
			assert.Equal(t, phaseOpen, c.phaseNow())

			c.toHalfOpen()
			assert.Equal(t, phaseHalfOpen, c.phaseNow())
		})
	})
}

func Test_circuit_cooldown(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一度も Open していない間は 0 を返す", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)
			c.onFailure(nil) // 閾値未満なので Closed のまま

			assert.Zero(t, c.cooldown())
		})

		t.Run("Open エピソードごとに backoff 系列の値を返す", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.onFailure(nil)
			assert.Equal(t, bo.Duration(0), c.cooldown())

			c.toHalfOpen()
			c.onPollFailure()

			assert.Equal(t, bo.Duration(1), c.cooldown())
		})
	})
}

func Test_circuit_trip(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Open へ遷移し、結果待ちの試行を手放して cooldown を確定する", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.mu.Lock()
			c.phase = phaseHalfOpen
			c.probe = &probeBatch{}
			c.trip()
			c.mu.Unlock()

			assert.Equal(t, phaseOpen, c.phase)
			assert.Nil(t, c.probe)
			assert.Equal(t, bo.Duration(0), c.curCooldown)
			assert.Equal(t, 1, c.openCount)
		})

		t.Run("Open を重ねるたび openCount が進み cooldown が指数的に伸びる", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.mu.Lock()
			c.trip()
			c.trip()
			c.mu.Unlock()

			assert.Equal(t, bo.Duration(1), c.curCooldown)
			assert.Equal(t, 2, c.openCount)
		})
	})
}

func Test_circuit_toHalfOpen(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Open からは Half-open へ遷移する", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.onFailure(nil)
			require.Equal(t, phaseOpen, c.phaseNow())

			c.toHalfOpen()

			assert.Equal(t, phaseHalfOpen, c.phaseNow())
		})

		t.Run("Open 以外の状態では遷移しない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			require.Equal(t, phaseClosed, c.phaseNow())

			c.toHalfOpen()

			assert.Equal(t, phaseClosed, c.phaseNow())
		})
	})
}

func Test_circuit_beginProbe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Half-open では試行を 1 つだけ始め、結果を待つ間は nil を返す", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 1)

			assert.Same(t, p, c.probe)
			assert.Nil(t, c.beginProbe())
		})

		t.Run("失敗した試行の次の Half-open では、別の試行を始める", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 1)
			c.onFailure(p)
			c.toHalfOpen()

			next := c.beginProbe()

			require.NotNil(t, next)
			assert.NotSame(t, p, next)
		})

		t.Run("Closed と Open では nil を返す", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, backoff.Exponential{Initial: time.Second, Max: time.Second, Multiplier: 2})
			assert.Nil(t, c.beginProbe())

			c.onFailure(nil)
			require.Equal(t, phaseOpen, c.phaseNow())
			assert.Nil(t, c.beginProbe())
		})
	})
}

func Test_circuit_probeReceived(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0 件なら Half-open のまま、別の試行を始められる", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 0)

			assert.Equal(t, phaseHalfOpen, c.phaseNow())
			next := c.beginProbe()
			require.NotNil(t, next)
			assert.NotSame(t, p, next)
		})

		t.Run("通常の受信と終わった試行の件数では、結果待ちの試行が変わらない", func(t *testing.T) {
			t.Parallel()

			c, old := halfOpenCircuit(t, 0)
			p := c.beginProbe()
			require.NotNil(t, p)
			c.probeReceived(p, 2)

			c.probeReceived(nil, 0)
			c.probeReceived(old, 0)

			assert.Same(t, p, c.probe)
			assert.Equal(t, 2, p.remaining)
		})
	})
}

func Test_circuit_onSuccess(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試行で届いた全件が成功した時に Closed へ戻り、失敗の数と cooldown の伸びを戻す", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 2)

			c.onSuccess(p)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())

			c.onSuccess(p)
			assert.Equal(t, phaseClosed, c.phaseNow())
			assert.Zero(t, c.failures)
			assert.Zero(t, c.openCount)
			assert.Nil(t, c.probe)

			c.onFailure(nil)
			c.toHalfOpen()
			assert.NotNil(t, c.beginProbe())
		})

		t.Run("試行の成功が並行しても、最後の 1 件がそろうまで Closed へ戻らない", func(t *testing.T) {
			t.Parallel()

			const n = 50
			c, p := halfOpenCircuit(t, n)

			var wg sync.WaitGroup
			for range n - 1 {
				wg.Go(func() { c.onSuccess(p) })
			}
			wg.Wait()
			assert.Equal(t, phaseHalfOpen, c.phaseNow())

			c.onSuccess(p)
			assert.Equal(t, phaseClosed, c.phaseNow())
		})

		t.Run("Closed での通常の受信の成功は、連続失敗を戻す", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)
			c.onFailure(nil)

			c.onSuccess(nil)

			c.onFailure(nil)
			assert.Equal(t, phaseClosed, c.phaseNow())
		})

		t.Run("通常の受信の成功では、Half-open も Open も cooldown も試行の残りも変わらない", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 1)
			cooldown := c.cooldown()

			c.onSuccess(nil)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())
			assert.Equal(t, cooldown, c.cooldown())
			assert.Equal(t, 1, p.remaining)

			c.onFailure(p)
			cooldown = c.cooldown()
			c.onSuccess(nil)
			assert.Equal(t, phaseOpen, c.phaseNow())
			assert.Equal(t, cooldown, c.cooldown())
		})

		t.Run("試行を始める前の Half-open では、通常の受信の成功で遷移しない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.onFailure(nil)
			c.toHalfOpen()

			c.onSuccess(nil)

			assert.Equal(t, phaseHalfOpen, c.phaseNow())
			assert.Equal(t, bo.Duration(0), c.cooldown())
			assert.NotNil(t, c.beginProbe())
		})

		t.Run("終わった試行の遅れた成功は、次の試行の前にも途中にも使わない", func(t *testing.T) {
			t.Parallel()

			c, old := halfOpenCircuit(t, 2)
			c.onFailure(old)
			c.toHalfOpen()

			c.onSuccess(old)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())

			p := c.beginProbe()
			require.NotNil(t, p)
			c.probeReceived(p, 1)
			c.onSuccess(old)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())
			assert.Equal(t, 1, p.remaining)
		})

		t.Run("終わった試行の遅れた成功は、Closed に戻った後の連続失敗を戻さない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)
			c.onFailure(nil)

			c.onSuccess(&probeBatch{remaining: 1})

			c.onFailure(nil)
			assert.Equal(t, phaseOpen, c.phaseNow())
		})
	})
}

func Test_circuit_onFailure(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Closed で連続失敗が閾値に達すると Open へ遷移する", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)
			c.onFailure(nil)
			assert.Equal(t, phaseClosed, c.phaseNow())

			c.onFailure(nil)
			assert.Equal(t, phaseOpen, c.phaseNow())
		})

		t.Run("試行の 1 件が失敗すると残りを待たずに Open へ戻り、残りの失敗では cooldown が伸びない", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 2)

			c.onFailure(p)
			assert.Equal(t, phaseOpen, c.phaseNow())
			assert.Equal(t, bo.Duration(1), c.cooldown())

			c.onFailure(p)
			assert.Equal(t, bo.Duration(1), c.cooldown())
			assert.Equal(t, 2, c.openCount)
		})

		t.Run("試行の成功の後の失敗でも、失敗の後の成功でも Open になる", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 2)
			c.onSuccess(p)
			c.onFailure(p)
			assert.Equal(t, phaseOpen, c.phaseNow())

			c, p = halfOpenCircuit(t, 2)
			c.onFailure(p)
			c.onSuccess(p)
			assert.Equal(t, phaseOpen, c.phaseNow())
		})

		t.Run("通常の受信の失敗では、Half-open も Open も cooldown も変わらない", func(t *testing.T) {
			t.Parallel()

			c, p := halfOpenCircuit(t, 1)

			c.onFailure(nil)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())
			assert.Same(t, p, c.probe)

			c.onFailure(p)
			cooldown := c.cooldown()
			c.onFailure(nil)
			assert.Equal(t, phaseOpen, c.phaseNow())
			assert.Equal(t, cooldown, c.cooldown())
		})

		t.Run("試行を始める前の Half-open では、通常の受信の失敗で遷移しない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.onFailure(nil)
			c.toHalfOpen()

			c.onFailure(nil)

			assert.Equal(t, phaseHalfOpen, c.phaseNow())
			assert.Equal(t, bo.Duration(0), c.cooldown())
			assert.NotNil(t, c.beginProbe())
		})

		t.Run("終わった試行の遅れた失敗は、次の試行の前にも途中にも Closed でも使わない", func(t *testing.T) {
			t.Parallel()

			c, old := halfOpenCircuit(t, 2)
			c.onFailure(old)
			c.toHalfOpen()

			c.onFailure(old)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())

			p := c.beginProbe()
			require.NotNil(t, p)
			c.probeReceived(p, 1)
			c.onFailure(old)
			assert.Equal(t, phaseHalfOpen, c.phaseNow())

			c.onSuccess(p)
			c.onFailure(old)
			assert.Equal(t, phaseClosed, c.phaseNow())
		})

		t.Run("閾値が 0 以下なら、連続して失敗しても Open にならない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(0, bo)
			for range 5 {
				c.onFailure(nil)
			}

			assert.Equal(t, phaseClosed, c.phaseNow())
		})
	})
}

func Test_circuit_onPollFailure(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Closed では処理の失敗と合わせて数え、閾値で Open へ遷移する", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)
			c.onFailure(nil)

			c.onPollFailure()

			assert.Equal(t, phaseOpen, c.phaseNow())
		})

		t.Run("Half-open では試行を手放して Open へ戻る", func(t *testing.T) {
			t.Parallel()

			c, _ := halfOpenCircuit(t, 0)
			require.NotNil(t, c.beginProbe())

			c.onPollFailure()

			assert.Equal(t, phaseOpen, c.phaseNow())
			assert.Equal(t, bo.Duration(1), c.cooldown())
			c.toHalfOpen()
			assert.NotNil(t, c.beginProbe())
		})

		t.Run("Open では状態と cooldown が変わらない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(1, bo)
			c.onFailure(nil)

			c.onPollFailure()

			assert.Equal(t, phaseOpen, c.phaseNow())
			assert.Equal(t, bo.Duration(0), c.cooldown())
		})

		t.Run("閾値が 0 以下なら Open にならない", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(0, bo)

			c.onPollFailure()

			assert.Equal(t, phaseClosed, c.phaseNow())
		})
	})
}

func Test_circuit_countFailure(t *testing.T) {
	t.Parallel()

	bo := backoff.Exponential{Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Closed だけで数え、閾値に達した時に Open へ遷移する", func(t *testing.T) {
			t.Parallel()

			c := newCircuit(2, bo)
			c.mu.Lock()
			defer c.mu.Unlock()

			c.countFailure()
			assert.Equal(t, 1, c.failures)
			assert.Equal(t, phaseClosed, c.phase)

			c.countFailure()
			assert.Equal(t, phaseOpen, c.phase)

			c.countFailure()
			assert.Equal(t, 2, c.failures)
			assert.Equal(t, 1, c.openCount)
		})
	})
}

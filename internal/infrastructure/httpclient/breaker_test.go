package httpclient

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testBreakerConfig() BreakerConfig {
	return BreakerConfig{
		FailureThreshold: 0.5,
		MinRequests:      4,
		OpenDuration:     10 * time.Second,
		HalfOpenProbes:   2,
	}
}

// recordClosedFailures は、closed 状態で n 件の失敗を記録します。
func recordClosedFailures(b *breaker, n int, now time.Time) {
	for range n {
		b.record(attemptFailed, now, b.generation)
	}
}

func Test_breaker_allow_record(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("MinRequests未満では失敗が続いてもclosedのまま", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 3, base)

			assert.Equal(t, breakerClosed, b.currentState())
			allowed, _ := b.allow(base)
			assert.True(t, allowed)
		})

		t.Run("MinRequests以上かつ失敗率が閾値以上でopenに倒れfail-fastする", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)

			assert.Equal(t, breakerOpen, b.currentState())
			allowed, _ := b.allow(base) // OpenDuration 未経過は通さない
			assert.False(t, allowed)
		})

		t.Run("OpenDuration経過でhalf-openへ遷移しプローブを通す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)

			allowed, _ := b.allow(base.Add(10 * time.Second))
			assert.True(t, allowed)
			assert.Equal(t, breakerHalfOpen, b.currentState())
		})

		t.Run("half-openでHalfOpenProbes件成功するとclosedへ戻る", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			allowed, gen := b.allow(now)
			require.True(t, allowed)
			b.record(attemptSucceeded, now, gen)
			allowed, gen = b.allow(now)
			require.True(t, allowed)
			b.record(attemptSucceeded, now, gen)

			assert.Equal(t, breakerClosed, b.currentState())
		})

		t.Run("回復後に再びMinRequests件失敗すると再openする", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())

			// 1 サイクル目: open → half-open → 成功で closed へ回復する。
			recordClosedFailures(b, 4, base)
			require.Equal(t, breakerOpen, b.currentState())

			now := base.Add(10 * time.Second)
			allowed, gen := b.allow(now)
			require.True(t, allowed)
			b.record(attemptSucceeded, now, gen)
			allowed, gen = b.allow(now)
			require.True(t, allowed)
			b.record(attemptSucceeded, now, gen)
			require.Equal(t, breakerClosed, b.currentState())

			// 2 サイクル目: toClosed のリセット後、再び MinRequests 件失敗で再 open する。
			recordClosedFailures(b, 4, now)
			assert.Equal(t, breakerOpen, b.currentState())
		})

		t.Run("open状態でのrecordはno-opで状態がopenのまま不変", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			require.Equal(t, breakerOpen, b.currentState())

			// open は allow が遷移を司るため record は無視され、状態は変わらない。
			b.record(attemptFailed, base, b.generation)
			assert.Equal(t, breakerOpen, b.currentState())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("half-openでプローブが失敗すると再びopenへ倒れる", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			allowed, gen := b.allow(now)
			require.True(t, allowed)
			b.record(attemptFailed, now, gen)

			assert.Equal(t, breakerOpen, b.currentState())

			// 再 open で openedAt がリセットされるため、OpenDuration 未経過の同時刻 allow は通さない。
			reAllowed, _ := b.allow(now)
			assert.False(t, reAllowed)
		})

		t.Run("half-openでHalfOpenProbesを超えるプローブは通さない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			a1, _ := b.allow(now)
			a2, _ := b.allow(now)
			a3, _ := b.allow(now)
			assert.True(t, a1)  // probe 1
			assert.True(t, a2)  // probe 2
			assert.False(t, a3) // 上限超過
		})

		t.Run("旧エポックの遅延成功は新エポックのクローズ判定に混入しない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			// エポック1: 2 プローブを承認し、1 つ目を失敗させて再び open へ倒す。
			_, gen1 := b.allow(now)
			_, genStale := b.allow(now) // 同エポックの遅延プローブ枠
			b.record(attemptFailed, now, gen1)
			require.Equal(t, breakerOpen, b.currentState())

			// エポック2へ遷移し、新たに 1 プローブを承認する。
			later := now.Add(10 * time.Second)
			allowed, gen3 := b.allow(later)
			require.True(t, allowed)
			require.Equal(t, breakerHalfOpen, b.currentState())

			// 旧エポックの遅延成功はエポック不一致で無視され、新エポックの成功にカウントされない。
			b.record(attemptSucceeded, later, genStale)
			assert.Equal(t, breakerHalfOpen, b.currentState())

			// 新エポックの成功は 1 件のみのため、まだ closed へは戻らない。
			b.record(attemptSucceeded, later, gen3)
			assert.Equal(t, breakerHalfOpen, b.currentState())
		})
	})
}

func Test_breaker_allow(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("closedは常にリクエストを通す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())

			allowed, gen := b.allow(base)
			assert.True(t, allowed)
			assert.Equal(t, breakerClosed, b.currentState())
			assert.Equal(t, b.generation, gen)
		})

		t.Run("openはOpenDuration経過でhalf-openへ遷移しプローブを通す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base) // openへ倒す

			allowed, _ := b.allow(base.Add(10 * time.Second)) // OpenDuration=10s 経過
			assert.True(t, allowed)
			assert.Equal(t, breakerHalfOpen, b.currentState())
		})

		t.Run("half-openはHalfOpenProbes件までプローブを通す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			allowed1, _ := b.allow(now) // 1件目
			allowed2, _ := b.allow(now) // 2件目
			assert.True(t, allowed1)
			assert.True(t, allowed2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("openはOpenDuration未経過なら通さずfail-fastする", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)

			allowed, _ := b.allow(base) // 未経過
			assert.False(t, allowed)
		})

		t.Run("half-openはHalfOpenProbesを超えるプローブを通さない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			b.allow(now) // 1件目
			b.allow(now) // 2件目
			allowed3, _ := b.allow(now)
			assert.False(t, allowed3) // 上限超過は通さない
		})
	})
}

func Test_breaker_record(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("closedの成功失敗を集計し閾値到達でopenへ倒す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // MinRequests=4, FailureThreshold=0.5
			recordClosedFailures(b, 4, base)

			assert.Equal(t, breakerOpen, b.currentState())
		})

		t.Run("half-openで失敗を記録するとopenへ戻る", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			_, gen := b.allow(now)
			b.record(attemptFailed, now, gen)

			assert.Equal(t, breakerOpen, b.currentState())
		})

		t.Run("half-openでHalfOpenProbes件成功するとclosedへ戻る", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			_, gen1 := b.allow(now)
			b.record(attemptSucceeded, now, gen1)
			_, gen2 := b.allow(now)
			b.record(attemptSucceeded, now, gen2)

			assert.Equal(t, breakerClosed, b.currentState())
		})

		t.Run("half-openの判定なしは返した枠の分だけ次のプローブを通す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			b.toHalfOpen()
			_, gen := b.allow(base)
			_, _ = b.allow(base)

			b.record(attemptIgnored, base, gen)

			allowed, _ := b.allow(base)
			assert.True(t, allowed)
			allowed, _ = b.allow(base)
			assert.False(t, allowed)
		})

		t.Run("half-openの判定なしは成功に数えない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			b.toHalfOpen()
			_, gen := b.allow(base)
			b.record(attemptSucceeded, base, gen)
			_, gen = b.allow(base)
			b.record(attemptIgnored, base, gen)
			require.Equal(t, breakerHalfOpen, b.currentState())

			allowed, gen := b.allow(base)
			require.True(t, allowed)
			b.record(attemptSucceeded, base, gen)

			assert.Equal(t, breakerClosed, b.currentState())
		})

		t.Run("HalfOpenProbesが0でも判定なしの後に次のプローブを通す", func(t *testing.T) {
			t.Parallel()

			config := testBreakerConfig()
			config.HalfOpenProbes = 0
			b := newBreaker(config)
			b.toOpen(base)
			now := base.Add(config.OpenDuration)
			_, gen := b.allow(now)

			b.record(attemptIgnored, now, gen)

			allowed, _ := b.allow(now)
			assert.True(t, allowed)
		})

		t.Run("closedの判定なしは件数に入らない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // MinRequests=4
			recordClosedFailures(b, 3, base)

			b.record(attemptIgnored, base, b.generation)
			require.Equal(t, breakerClosed, b.currentState())

			recordClosedFailures(b, 1, base)
			assert.Equal(t, breakerOpen, b.currentState())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("closedで別エポックの遅延結果は件数に入らない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // MinRequests=4
			_, stale := b.allow(base)
			b.toOpen(base)
			b.toHalfOpen()
			b.toClosed()

			for range 4 {
				b.record(attemptFailed, base, stale)
				b.record(attemptSucceeded, base, stale)
			}
			require.Equal(t, breakerClosed, b.currentState())

			recordClosedFailures(b, 3, base)
			assert.Equal(t, breakerClosed, b.currentState())
		})

		t.Run("half-openで別エポックの判定なしは枠を増やさない", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			b.toHalfOpen()
			_, stale := b.allow(base)
			b.toOpen(base)
			b.toHalfOpen()
			_, _ = b.allow(base)
			_, _ = b.allow(base)

			b.record(attemptIgnored, base, stale)

			allowed, _ := b.allow(base)
			assert.False(t, allowed)
		})

		t.Run("half-openで別エポックの遅延結果は無視する", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordClosedFailures(b, 4, base)
			now := base.Add(10 * time.Second)

			_, gen := b.allow(now)
			b.record(attemptFailed, now, gen-1) // 古いエポックの遅延結果

			assert.Equal(t, breakerHalfOpen, b.currentState()) // 無視されopenへ倒れない
		})
	})
}

func Test_breaker_recordProbe(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功は回復に必要な数へ足す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // HalfOpenProbes=2
			b.toHalfOpen()

			b.recordProbe(attemptSucceeded, base)
			require.Equal(t, breakerHalfOpen, b.state)
			b.recordProbe(attemptSucceeded, base)

			assert.Equal(t, breakerClosed, b.state)
		})

		t.Run("失敗はその時刻でopenへ戻す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			b.toHalfOpen()

			b.recordProbe(attemptFailed, base)

			assert.Equal(t, breakerOpen, b.state)
			assert.Equal(t, base, b.openedAt)
		})

		t.Run("判定なしは枠だけを1つ返す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			b.toHalfOpen()
			b.halfOpenProbes = 2

			b.recordProbe(attemptIgnored, base)

			assert.Equal(t, breakerHalfOpen, b.state)
			assert.Equal(t, 1, b.halfOpenProbes)
			assert.Zero(t, b.halfOpenSuccess)
		})
	})
}

func Test_breaker_shouldOpen(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	// recordOutcomes は、closed 状態で失敗 fail 件・成功 success 件を記録します。
	recordOutcomes := func(b *breaker, fail, success int) {
		for range fail {
			b.record(attemptFailed, base, b.generation)
		}
		for range success {
			b.record(attemptSucceeded, base, b.generation)
		}
	}

	assertOpensAt := func(t *testing.T, successes, failuresToOpen int) {
		t.Helper()
		b := newBreaker(DefaultProfile().Breaker)
		recordOutcomes(b, 0, successes)
		recordOutcomes(b, failuresToOpen-1, 0)
		require.Equal(t, breakerClosed, b.currentState())

		recordOutcomes(b, 1, 0)

		assert.Equal(t, breakerOpen, b.currentState())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗率が閾値ちょうど_2失敗2成功_0.5_でopenする", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // MinRequests=4, FailureThreshold=0.5
			recordOutcomes(b, 2, 2)

			assert.Equal(t, breakerOpen, b.currentState())
		})

		t.Run("閾値1.0では19/20の失敗でclosedのまま20/20でopenする", func(t *testing.T) {
			t.Parallel()

			config := DefaultProfile().Breaker // MinRequests=20
			config.FailureThreshold = 1
			b := newBreaker(config)
			recordOutcomes(b, 0, 1)
			recordOutcomes(b, 19, 0)
			require.Equal(t, breakerClosed, b.currentState())

			recordOutcomes(b, 1, 0)

			assert.Equal(t, breakerOpen, b.currentState())
		})

		t.Run("既定の設定では成功0件の後の連続失敗20件目でopenする", func(t *testing.T) {
			t.Parallel()
			assertOpensAt(t, 0, 20)
		})

		t.Run("既定の設定では成功1件の後の連続失敗19件目でopenする", func(t *testing.T) {
			t.Parallel()
			assertOpensAt(t, 1, 19)
		})

		t.Run("既定の設定では成功10件の後の連続失敗10件目でopenする", func(t *testing.T) {
			t.Parallel()
			assertOpensAt(t, 10, 10)
		})

		t.Run("既定の設定では成功19件の後の連続失敗10件目でopenする", func(t *testing.T) {
			t.Parallel()
			assertOpensAt(t, 19, 10)
		})

		t.Run("既定の設定では成功20件の後の連続失敗10件目でopenする", func(t *testing.T) {
			t.Parallel()
			assertOpensAt(t, 20, 10)
		})

		t.Run("窓から外れた古い失敗は失敗率に数えない", func(t *testing.T) {
			t.Parallel()

			config := testBreakerConfig() // MinRequests=4
			config.FailureThreshold = 0.3
			b := newBreaker(config)
			recordOutcomes(b, 1, 3)
			recordOutcomes(b, 1, 0) // 累積なら 2/5 で open する

			assert.Equal(t, breakerClosed, b.currentState())
		})

		t.Run("失敗率が閾値未満_1失敗3成功_0.25_ならclosedのまま", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			recordOutcomes(b, 1, 3)

			assert.Equal(t, breakerClosed, b.currentState())
		})
	})
}

func Test_breakerManager_get(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じDownstreamには同一breakerを返す", func(t *testing.T) {
			t.Parallel()

			m := newBreakerManager()
			b1 := m.get("a", testBreakerConfig())
			b2 := m.get("a", testBreakerConfig())
			assert.Same(t, b1, b2)
		})

		t.Run("異なるDownstreamには別breakerを返す", func(t *testing.T) {
			t.Parallel()

			m := newBreakerManager()
			b1 := m.get("a", testBreakerConfig())
			b2 := m.get("b", testBreakerConfig())
			assert.NotSame(t, b1, b2)
		})
	})
}

func Test_breaker_currentState(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成直後はclosedを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, breakerClosed, newBreaker(testBreakerConfig()).currentState())
		})

		t.Run("open化した後はopenを返す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			b.toOpen(base)

			assert.Equal(t, breakerOpen, b.currentState())
		})

		t.Run("half-openへ遷移した後はhalf-openを返す", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			b.toHalfOpen()

			assert.Equal(t, breakerHalfOpen, b.currentState())
		})
	})
}

func Test_breaker_toOpen(t *testing.T) {
	t.Parallel()

	openedAt := time.Unix(2000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("openへ倒しopen開始時刻を記録しエポックを進めプローブ計数を初期化する", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			b.toHalfOpen()
			b.halfOpenProbes = 2
			b.halfOpenSuccess = 1
			before := b.generation

			b.toOpen(openedAt)

			assert.Equal(t, breakerOpen, b.currentState())
			assert.Equal(t, openedAt, b.openedAt)
			assert.Equal(t, before+1, b.generation)
			assert.Zero(t, b.halfOpenProbes)
			assert.Zero(t, b.halfOpenSuccess)
		})
	})
}

func Test_breaker_toHalfOpen(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("half-openへ遷移しエポックを進めプローブ計数を初期化する", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig())
			b.toOpen(time.Unix(2000, 0))
			b.halfOpenProbes = 2
			b.halfOpenSuccess = 1
			before := b.generation

			b.toHalfOpen()

			assert.Equal(t, breakerHalfOpen, b.currentState())
			assert.Equal(t, before+1, b.generation)
			assert.Zero(t, b.halfOpenProbes)
			assert.Zero(t, b.halfOpenSuccess)
		})
	})
}

func Test_breaker_toClosed(t *testing.T) {
	t.Parallel()

	base := time.Unix(1000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("closedへ戻しエポックを進めて失敗率の集計をリセットする", func(t *testing.T) {
			t.Parallel()

			b := newBreaker(testBreakerConfig()) // MinRequests=4
			recordClosedFailures(b, 3, base)     // MinRequests 未満の失敗を積む
			b.toHalfOpen()
			b.halfOpenProbes = 2
			b.halfOpenSuccess = 2
			before := b.generation

			b.toClosed()

			assert.Equal(t, breakerClosed, b.currentState())
			assert.Equal(t, before+1, b.generation)
			assert.Empty(t, b.window.failed)
			assert.Zero(t, b.window.failures)
			assert.Zero(t, b.halfOpenProbes)
			assert.Zero(t, b.halfOpenSuccess)
		})
	})
}

func Test_newBreaker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した設定を保持しclosed状態のbreakerを返す", func(t *testing.T) {
			t.Parallel()

			config := testBreakerConfig()

			b := newBreaker(config)

			require.NotNil(t, b)
			assert.Equal(t, config, b.config)
			assert.Equal(t, breakerClosed, b.currentState())
			assert.Equal(t, config.MinRequests, b.window.size)
			assert.Empty(t, b.window.failed)
		})
	})
}

func Test_newBreakerManager(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("breakerを1件も持たない初期化済みのmanagerを返す", func(t *testing.T) {
			t.Parallel()

			m := newBreakerManager()

			assert.NotNil(t, m.breakers)
			assert.Empty(t, m.breakers)
		})
	})
}

func Test_newOutcomeWindow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した件数の空の窓を返す", func(t *testing.T) {
			t.Parallel()

			w := newOutcomeWindow(4)

			assert.Equal(t, 4, w.size)
			assert.Empty(t, w.failed)
		})

		t.Run("1未満の件数は1件として扱う", func(t *testing.T) {
			t.Parallel()

			zero, negative := newOutcomeWindow(0), newOutcomeWindow(-1)

			assert.Equal(t, 1, zero.size)
			assert.Equal(t, 1, negative.size)
		})
	})
}

func Test_outcomeWindow_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("満杯の後は最も古い結果から入れ替え失敗数を追従させる", func(t *testing.T) {
			t.Parallel()

			w := newOutcomeWindow(3)
			outcomes := []bool{true, false, true, false, false, false, true, true}
			failures := make([]int, 0, len(outcomes))
			for _, failed := range outcomes {
				w.add(failed)
				failures = append(failures, w.failures)
			}

			assert.Equal(t, []int{1, 1, 2, 1, 1, 0, 1, 2}, failures)
			assert.Len(t, w.failed, 3)
		})
	})
}

func Test_outcomeWindow_full(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓の件数がそろったときに初めて真になる", func(t *testing.T) {
			t.Parallel()

			w := newOutcomeWindow(2)
			w.add(false)
			assert.False(t, w.full())

			w.add(false)

			assert.True(t, w.full())
		})
	})
}

func Test_outcomeWindow_failureRate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓の中の失敗の割合を返す", func(t *testing.T) {
			t.Parallel()

			w := newOutcomeWindow(4)
			for _, failed := range []bool{true, false, false, false} {
				w.add(failed)
			}

			assert.InDelta(t, 0.25, w.failureRate(), 1e-9)
		})
	})
}

func Test_outcomeWindow_reset(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ替えの途中で空にしても次の窓は最初から数える", func(t *testing.T) {
			t.Parallel()

			w := newOutcomeWindow(3)
			for range 4 {
				w.add(true)
			}

			w.reset()

			assert.False(t, w.full())
			for _, failed := range []bool{true, false, false, false} {
				w.add(failed)
			}
			assert.True(t, w.full())
			assert.Zero(t, w.failures)
		})
	})
}

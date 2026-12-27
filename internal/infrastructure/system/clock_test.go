package system

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Clockを生成する", func(t *testing.T) {
			t.Parallel()

			assert.NotNil(t, NewClock())
		})
	})
}

func Test_systemClock_Now(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("現在時刻を返す", func(t *testing.T) {
			t.Parallel()

			now := NewClock().Now()
			require.WithinDuration(t, time.Now(), now, time.Second)
		})

		t.Run("マイクロ秒未満を切り捨てる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				boundary := time.Now()
				time.Sleep(789 * time.Nanosecond)

				assert.WithinDuration(t, boundary, NewClock().Now(), 0)
			})
		})

		t.Run("単調時計の値を残す", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, NewClock().Now().String(), " m=")
		})
	})
}

func Test_truncateToMicrosecond(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マイクロ秒未満を切り捨て時差を保つ", func(t *testing.T) {
			t.Parallel()

			loc := time.FixedZone("UTC+9", 9*60*60)

			assert.Equal(t,
				time.Date(2026, time.July, 25, 12, 0, 0, 123_456_000, loc),
				truncateToMicrosecond(time.Date(2026, time.July, 25, 12, 0, 0, 123_456_789, loc)),
			)
		})

		t.Run("1970年より前でも過去の側へ切り捨てる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				time.Date(1969, time.December, 31, 23, 59, 59, 999_999_000, time.UTC),
				truncateToMicrosecond(time.Date(1969, time.December, 31, 23, 59, 59, 999_999_999, time.UTC)),
			)
		})

		t.Run("端数の無い時刻は変えない", func(t *testing.T) {
			t.Parallel()

			at := time.Date(2026, time.July, 25, 12, 0, 0, 123_456_000, time.UTC)

			assert.Equal(t, at, truncateToMicrosecond(at))
		})
	})
}

func TestNewSleeper(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Sleeperを生成する", func(t *testing.T) {
			t.Parallel()

			assert.NotNil(t, NewSleeper())
		})
	})
}

func Test_systemClock_Sleep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定時間経過まで待機して_nilを返す", func(t *testing.T) {
			t.Parallel()

			start := time.Now()
			err := NewSleeper().Sleep(context.Background(), 20*time.Millisecond)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, time.Since(start), 20*time.Millisecond)
		})

		t.Run("待機時間が0以下なら即座にnilを返す", func(t *testing.T) {
			t.Parallel()

			err := NewSleeper().Sleep(context.Background(), 0)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機中にctxがキャンセルされたらctxのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := NewSleeper().Sleep(ctx, time.Hour)
			require.ErrorIs(t, err, context.Canceled)
		})

		t.Run("待機時間が0以下でctxが既にキャンセル済みならctxのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := NewSleeper().Sleep(ctx, 0)
			require.ErrorIs(t, err, context.Canceled)
		})
	})
}

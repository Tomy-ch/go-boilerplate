package sqs

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
)

const testExtendFactor = 2

func TestConfig_Validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機が下限の 0 なら成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{WaitTimeSeconds: 0, VisibilityTimeout: 30}.Validate(0, testExtendFactor))
		})

		t.Run("待機が上限の 20 なら成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{WaitTimeSeconds: 20, VisibilityTimeout: 30}.Validate(0, testExtendFactor))
		})

		t.Run("可視性が 0 なら成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 0}.Validate(0, testExtendFactor))
		})

		t.Run("可視性が 1 なら成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 1}.Validate(0, testExtendFactor))
		})

		t.Run("可視性が上限の 43200 なら成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 43200}.Validate(0, testExtendFactor))
		})

		t.Run("延長の周期が負値なら延長無効として成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 1}.Validate(-time.Second, testExtendFactor))
		})

		t.Run("延長の周期が可視性より短ければ成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 30}.Validate(30*time.Second-time.Nanosecond, testExtendFactor))
		})

		t.Run("可視性が 0 なら延長の周期と比べない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 0}.Validate(time.Hour, testExtendFactor))
		})

		t.Run("最初の延長が 12 時間に収まる周期なら成功する", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Config{VisibilityTimeout: 43200}.Validate(4*time.Hour-time.Nanosecond, testExtendFactor))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機が負値だとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{WaitTimeSeconds: -1, VisibilityTimeout: 30}.Validate(0, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "wait time")
		})

		t.Run("待機が 21 だとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{WaitTimeSeconds: 21, VisibilityTimeout: 30}.Validate(0, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "wait time")
		})

		t.Run("可視性が負値だとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{VisibilityTimeout: -1}.Validate(0, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "visibility timeout")
		})

		t.Run("可視性が 43201 だとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{VisibilityTimeout: 43201}.Validate(0, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "visibility timeout")
		})

		t.Run("延長の周期が可視性と同じだとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{VisibilityTimeout: 30}.Validate(30*time.Second, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "shorter than visibility timeout")
		})

		t.Run("延長の周期が可視性より長いとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{VisibilityTimeout: 30}.Validate(40*time.Second, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "shorter than visibility timeout")
		})

		t.Run("最初の延長が 12 時間に届く周期だとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{VisibilityTimeout: 43200}.Validate(4*time.Hour, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "extension")
		})

		t.Run("渡された倍率で 12 時間に届く周期だとErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			cfg := Config{VisibilityTimeout: 43200}
			require.NoError(t, cfg.Validate(3*time.Hour, testExtendFactor))
			require.ErrorIs(t, cfg.Validate(3*time.Hour, testExtendFactor+1), ErrInvalidConfig)
		})

		t.Run("可視性が 0 でも周期が巨大ならErrInvalidConfigを返す", func(t *testing.T) {
			t.Parallel()

			err := Config{VisibilityTimeout: 0}.Validate(math.MaxInt64, testExtendFactor)
			require.ErrorIs(t, err, ErrInvalidConfig)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			require.ErrorContains(t, err, "extension")
		})
	})
}

func Test_extendable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("周期と延長の合計が 12 時間に満たなければ true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, extendable(3*time.Hour-time.Nanosecond, 3))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("周期と延長の合計が 12 時間ちょうどなら false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, extendable(3*time.Hour, 3))
		})

		t.Run("延長を秒に切り上げると 12 時間を超えるなら false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, extendable(6171*time.Second+400*time.Millisecond, 6))
		})

		t.Run("倍率との乗算が桁あふれする組でも false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, extendable(1<<34, 1<<30))
		})

		t.Run("倍率が 1 に満たなければ false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, extendable(time.Second, 0))
		})
	})
}

package httpclient

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_staticRegistry_Profile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録済みキーは対応するProfileを返す", func(t *testing.T) {
			t.Parallel()

			custom := DefaultProfile()
			custom.MaxAttempts = 99
			reg := NewRegistry(map[Downstream]Profile{"known": custom})

			got := reg.Profile("known")

			assert.Equal(t, 99, got.MaxAttempts)
		})

		t.Run("未登録キーはfallbackのDefaultProfileを返す", func(t *testing.T) {
			t.Parallel()

			reg := NewRegistry(map[Downstream]Profile{})

			got := reg.Profile("unknown")

			assert.Equal(t, DefaultProfile(), got)
		})
	})
}

func Test_BreakerConfig_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閾値が0より大きく件数が1なら有効", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: math.SmallestNonzeroFloat64, MinRequests: 1}

			require.NoError(t, config.validate())
		})

		t.Run("閾値1.0は有効", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: 1, MinRequests: 20}

			require.NoError(t, config.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閾値0はErrInvalidBreakerConfigを返す", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: 0, MinRequests: 1}

			err := config.validate()

			require.ErrorIs(t, err, ErrInvalidBreakerConfig)
			require.ErrorContains(t, err, "FailureThreshold")
		})

		t.Run("負の閾値はErrInvalidBreakerConfigを返す", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: -0.5, MinRequests: 1}

			err := config.validate()

			require.ErrorIs(t, err, ErrInvalidBreakerConfig)
			require.ErrorContains(t, err, "FailureThreshold")
		})

		t.Run("1.0を超える閾値はErrInvalidBreakerConfigを返す", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: 1.01, MinRequests: 1}

			err := config.validate()

			require.ErrorIs(t, err, ErrInvalidBreakerConfig)
			require.ErrorContains(t, err, "FailureThreshold")
		})

		t.Run("NaNの閾値はErrInvalidBreakerConfigを返す", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: math.NaN(), MinRequests: 1}

			err := config.validate()

			require.ErrorIs(t, err, ErrInvalidBreakerConfig)
			require.ErrorContains(t, err, "FailureThreshold")
		})

		t.Run("件数0はErrInvalidBreakerConfigを返す", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: 0.5, MinRequests: 0}

			err := config.validate()

			require.ErrorIs(t, err, ErrInvalidBreakerConfig)
			require.ErrorContains(t, err, "MinRequests")
		})

		t.Run("負の件数はErrInvalidBreakerConfigを返す", func(t *testing.T) {
			t.Parallel()

			config := BreakerConfig{FailureThreshold: 0.5, MinRequests: -1}

			err := config.validate()

			require.ErrorIs(t, err, ErrInvalidBreakerConfig)
			require.ErrorContains(t, err, "MinRequests")
		})
	})
}

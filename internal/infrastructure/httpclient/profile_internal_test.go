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

		for name, config := range map[string]BreakerConfig{
			"既定の設定": DefaultProfile().Breaker,
			"範囲の下端": {FailureThreshold: math.SmallestNonzeroFloat64, MinRequests: 1},
			"範囲の上端": {FailureThreshold: 1, MinRequests: math.MaxInt},
		} {
			t.Run(name+"は有効", func(t *testing.T) {
				t.Parallel()
				require.NoError(t, config.validate())
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			config BreakerConfig
			field  string
		}{
			"閾値0":       {BreakerConfig{FailureThreshold: 0, MinRequests: 1}, "FailureThreshold"},
			"負の閾値":      {BreakerConfig{FailureThreshold: -0.5, MinRequests: 1}, "FailureThreshold"},
			"1.0を超える閾値": {BreakerConfig{FailureThreshold: 1.01, MinRequests: 1}, "FailureThreshold"},
			"NaNの閾値":    {BreakerConfig{FailureThreshold: math.NaN(), MinRequests: 1}, "FailureThreshold"},
			"件数0":       {BreakerConfig{FailureThreshold: 0.5, MinRequests: 0}, "MinRequests"},
			"負の件数":      {BreakerConfig{FailureThreshold: 0.5, MinRequests: -1}, "MinRequests"},
		} {
			t.Run(name+"はErrInvalidBreakerConfigを返す", func(t *testing.T) {
				t.Parallel()

				err := tc.config.validate()

				require.ErrorIs(t, err, ErrInvalidBreakerConfig)
				require.ErrorContains(t, err, tc.field)
			})
		}
	})
}

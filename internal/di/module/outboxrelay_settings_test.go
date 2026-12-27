package module

import (
	"math"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	outboxengine "go-boilerplate/internal/controller/outbox"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/safecast"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_provideRelaySettings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("BatchSize が正なら設定値をそのまま使う", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.BatchSize = 50 }))

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, int32(50), got.BatchSize)
			assert.Equal(t, cfg.PollInterval(), got.PollInterval)
			assert.Equal(t, cfg.ErrorBackoff(), got.ErrorBackoff)
		})

		t.Run("BatchSize が int32 の上限なら設定値をそのまま使う", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.BatchSize = math.MaxInt32
			}))

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, int32(math.MaxInt32), got.BatchSize)
		})

		t.Run("BatchSize が 0 なら DefaultBatchSize に clamp する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.BatchSize = 0 }))
			require.Equal(t, 0, cfg.BatchSize())

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, outboxuc.DefaultBatchSize, got.BatchSize)
			assert.Equal(t, cfg.PollInterval(), got.PollInterval)
			assert.Equal(t, cfg.ErrorBackoff(), got.ErrorBackoff)
		})

		t.Run("BatchSize が負なら DefaultBatchSize に clamp する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.BatchSize = -1 }))
			require.Equal(t, -1, cfg.BatchSize())

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, outboxuc.DefaultBatchSize, got.BatchSize)
			assert.Equal(t, cfg.PollInterval(), got.PollInterval)
			assert.Equal(t, cfg.ErrorBackoff(), got.ErrorBackoff)
		})

		t.Run("PollInterval が正なら設定値をそのまま使う", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.PollInterval = 3 * time.Second
			}))

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, 3*time.Second, got.PollInterval)
		})

		t.Run("PollInterval が 0 なら既定値に clamp する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.PollInterval = 0 }))
			require.Equal(t, time.Duration(0), cfg.PollInterval())

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, defaultRelayPollInterval, got.PollInterval)
		})

		t.Run("PollInterval が負なら既定値に clamp する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.PollInterval = -1 }))
			require.Equal(t, time.Duration(-1), cfg.PollInterval())

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, defaultRelayPollInterval, got.PollInterval)
		})

		t.Run("ErrorBackoff が正なら設定値をそのまま使う", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.ErrorBackoff = 7 * time.Second
			}))

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, 7*time.Second, got.ErrorBackoff)
		})

		t.Run("ErrorBackoff が 0 なら既定値に clamp する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.ErrorBackoff = 0 }))
			require.Equal(t, time.Duration(0), cfg.ErrorBackoff())

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, defaultRelayErrorBackoff, got.ErrorBackoff)
		})

		t.Run("ErrorBackoff が負なら既定値に clamp する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Outbox.ErrorBackoff = -1 }))
			require.Equal(t, time.Duration(-1), cfg.ErrorBackoff())

			got, err := provideRelaySettings(cfg)
			require.NoError(t, err)

			assert.Equal(t, defaultRelayErrorBackoff, got.ErrorBackoff)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("BatchSize が int32 の範囲を超える場合、ErrOverflow を返す", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewOutboxConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Outbox.BatchSize = math.MaxInt32 + 1
			}))

			got, err := provideRelaySettings(cfg)

			require.ErrorIs(t, err, safecast.ErrOverflow)
			assert.Equal(t, outboxengine.Settings{}, got)
		})
	})
}

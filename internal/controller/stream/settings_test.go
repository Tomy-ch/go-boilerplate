package stream

import (
	"testing"

	"github.com/stretchr/testify/assert"

	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

// TestRevocationRetentionCoversConnection は、失効の記録が、記録の範囲で発行された最後の ticket で張られた接続の
// 寿命まで残ることを固定します（production の対応物は無い）。
func TestRevocationRetentionCoversConnection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("余白と ticket の期限と接続の寿命の合計が記録の保持期間に収まる", func(t *testing.T) {
			t.Parallel()

			longest := ucrealtime.RevocationMargin + ucrealtime.TicketTTL + maxConnectionLifetime

			assert.LessOrEqual(t, longest, ucrealtime.RevocationRetention)
		})
	})
}

func TestSettings_withDefaults(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ゼロ値は既定値に寄る", func(t *testing.T) {
			t.Parallel()

			got := Settings{}.withDefaults()

			assert.Equal(t, DefaultMaxConnections, got.MaxConnections)
			assert.Equal(t, DefaultReplayConcurrency, got.ReplayConcurrency)
		})

		t.Run("負の値も既定値に寄る", func(t *testing.T) {
			t.Parallel()

			got := Settings{MaxConnections: -1, ReplayConcurrency: -1}.withDefaults()

			assert.Equal(t, DefaultMaxConnections, got.MaxConnections)
			assert.Equal(t, DefaultReplayConcurrency, got.ReplayConcurrency)
		})

		t.Run("設定された値はそのまま残る", func(t *testing.T) {
			t.Parallel()

			got := Settings{MaxConnections: 3, ReplayConcurrency: 1}.withDefaults()

			assert.Equal(t, 3, got.MaxConnections)
			assert.Equal(t, 1, got.ReplayConcurrency)
		})
	})
}

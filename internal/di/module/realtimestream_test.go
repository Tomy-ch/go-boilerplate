package module

import (
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/stream"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	mock_realtime "go-boilerplate/internal/usecase/realtime/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// newTestRegistry は、provider が返す registry を組み立てます（依存はすべて test 用）。
func newTestRegistry(t *testing.T) *stream.Registry {
	t.Helper()

	ctrl := gomock.NewController(t)

	return provideConnectionRegistry(
		config.NewRealtimeConfig(config.MockConfigForTest(t)),
		mock_realtime.NewMockReplayer(ctrl),
		mock_clock.NewMockSleeper(ctrl),
		logging.NewTestLogger(t),
		observability.NewNoopTracerFactory(t),
		otelmetrics.NewNoopRealtimeMetrics(t),
		provideRealtimeHealth(mock_rt.NewMockEventLogStore(ctrl)),
	)
}

func Test_newStreamSettings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続数上限と replay 同時実行数がそれぞれの設定へ写る", func(t *testing.T) {
			t.Parallel()

			cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
			// 2 つの値が違うことが、取り違えを検出できる前提そのもの。
			require.NotEqual(t, cfg.MaxConnections(), cfg.ReplayConcurrency())

			set := newStreamSettings(cfg)

			assert.Equal(t, cfg.MaxConnections(), set.MaxConnections)
			assert.Equal(t, cfg.ReplayConcurrency(), set.ReplayConcurrency)
		})
	})
}

func Test_provideConnectionRegistry(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, newTestRegistry(t))
}

func Test_provideStreamer(t *testing.T) {
	t.Parallel()

	registry := newTestRegistry(t)

	assert.Same(t, registry, provideStreamer(registry), "registry がそのまま Streamer として出ること")
}

func Test_provideWaker(t *testing.T) {
	t.Parallel()

	registry := newTestRegistry(t)

	assert.Same(t, registry, provideWaker(registry), "Streamer と同じ registry が wakeup の受け口になること")
}

func Test_provideRevoker(t *testing.T) {
	t.Parallel()

	registry := newTestRegistry(t)

	assert.Same(t, registry, provideRevoker(registry), "Streamer と同じ registry が失効の受け口になること")
}

func Test_provideRevocationChecker(t *testing.T) {
	t.Parallel()

	tickets := mock_rt.NewMockStreamTicketStore(gomock.NewController(t))
	tf := observability.NewNoopTracerFactory(t)

	assert.Equal(t, ucrealtime.NewRevocationChecker(tickets, tf), provideRevocationChecker(tickets, tf))
}

func Test_provideRevocationReconciler(t *testing.T) {
	t.Parallel()

	registry := newTestRegistry(t)
	checker := mock_realtime.NewMockRevocationChecker(gomock.NewController(t))

	assert.Equal(t, stream.NewRevocationReconciler(registry, checker), provideRevocationReconciler(registry, checker),
		"Streamer と同じ registry の接続を照合すること")
}

func Test_provideRealtimeStreamDrainer(t *testing.T) {
	t.Parallel()

	d := provideRealtimeStreamDrainer(newTestRegistry(t))

	assert.Equal(t, "realtime-stream", d.Name)
	require.NotNil(t, d.Drain)
	require.NoError(t, d.Drain(t.Context()), "接続が 1 本も無ければ drain は即座に終わる")
}

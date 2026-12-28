package stream

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
)

// sseTestDeadline は、encoder のテストで 1 回の書き込みに与える猶予です。
const sseTestDeadline = 2 * time.Second

// tick の待ちを識別する名前。fakeSleeper は要求された待ち時間からこれを引きます。
const (
	tickHeartbeat = "heartbeat"
	tickLifetime  = "lifetime"
	tickCatchUp   = "catchup"
)

// waitTimeout は、テストが合図を待つ上限です。超えたら実装が動いていないので落とします。
const waitTimeout = 3 * time.Second

// sseTestOccurredAt は、封筒の発生時刻として使う基準時刻です。
var sseTestOccurredAt = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// testRequest は、検証を通った接続の要求です。
var testRequest = StreamRequest{Subject: "subject-1", Destination: "stream-1", Scope: "read", Cursor: 0}

// fakeFanoutHealth は、fan-out の縮退を試験から切り替えるための受け口です。
type fakeFanoutHealth struct{ degraded atomic.Bool }

// fakeSleeper は、待ち時間ごとにテストの合図を待つ Sleeper です。heartbeat / lifetime / catch-up は
// 待ち時間が違うので、テストは起こしたい tick だけを名指しで起こせます。実時間は 1 度も進みません。
type fakeSleeper struct {
	mu    sync.Mutex
	gates map[string]chan struct{}
}

// captureSSE は、実 network 上で body を走らせ、client が受け取った生のバイト列を返します。
// httptest.ResponseRecorder では write deadline も flush も検証できないため、実サーバーを立てます。
func captureSSE(t *testing.T, body func(w *sseWriter) error) (string, error) {
	t.Helper()

	var writeErr error
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, _ *http.Request) {
		defer close(done)
		writeErr = body(newSSEWriter(res, sseTestDeadline))
	}))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	res, err := srv.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = res.Body.Close() })

	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	<-done

	return string(raw), writeErr
}

func (f *fakeFanoutHealth) FanoutDegraded() bool { return f.degraded.Load() }

// testRegistry は、mock の Replayer と合図待ちの Sleeper を持つ registry を作ります。
func testRegistry(t *testing.T, set Settings) (*Registry, *mock_ucrealtime.MockReplayer, *fakeSleeper) {
	t.Helper()

	reg, replayer, sleeper, _ := testRegistryWithHealth(t, set)

	return reg, replayer, sleeper
}

// testRegistryWithHealth は、fan-out の縮退を切り替えられる registry を作ります。
func testRegistryWithHealth(
	t *testing.T, set Settings,
) (*Registry, *mock_ucrealtime.MockReplayer, *fakeSleeper, *fakeFanoutHealth) {
	t.Helper()

	replayer := mock_ucrealtime.NewMockReplayer(gomock.NewController(t))
	sleeper := newFakeSleeper()
	health := &fakeFanoutHealth{}
	reg := NewRegistry(replayer, sleeper, logging.NewTestLogger(t), observability.NewNoopTracerFactory(t),
		otelmetrics.NewNoopRealtimeMetrics(t), health, set)

	return reg, replayer, sleeper, health
}

// recordedRegistry は、計測を読み出せる registry を作ります。replay の枠は 1 本だけです。
func recordedRegistry(t *testing.T) (*Registry, *testkit.MetricRecorder) {
	t.Helper()

	reg, _, _ := testRegistry(t, Settings{ReplayConcurrency: 1})
	rec := testkit.NewMetricRecorder(t)
	reg.metrics = recordedMetrics(t, rec)

	return reg, rec
}

// doStreamRequest は、srv へ 1 本繋いでレスポンスを返します。
func doStreamRequest(t *testing.T, srv *httptest.Server) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	res, err := srv.Client().Do(req)
	require.NoError(t, err)

	return res
}

// readLine は、1 行読みます。届かなければテストを落とします。
func readLine(t *testing.T, r *bufio.Reader) string {
	t.Helper()

	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- result{line: line, err: err}
	}()

	select {
	case got := <-ch:
		require.NoError(t, got.err)

		return got.line
	case <-time.After(waitTimeout):
		t.Fatal("SSE の行が届かなかった")

		return ""
	}
}

func newFakeSleeper() *fakeSleeper {
	return &fakeSleeper{gates: map[string]chan struct{}{}}
}

// Sleep は、d が指す tick の合図が来るまで待ちます。
func (s *fakeSleeper) Sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-s.gate(tickNameOf(d)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// tick は、name の待ちを 1 回だけ起こします。合図の受け手が居なければ落とします。
func (s *fakeSleeper) tick(t *testing.T, name string) {
	t.Helper()

	select {
	case s.gate(name) <- struct{}{}:
	case <-time.After(waitTimeout):
		t.Fatalf("%s の待ちが起きなかった", name)
	}
}

func (s *fakeSleeper) gate(name string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.gates[name] == nil {
		s.gates[name] = make(chan struct{})
	}

	return s.gates[name]
}

// tickNameOf は、要求された待ち時間から tick の種類を引きます。catch-up は jitter が乗るので既定に落ちます。
func tickNameOf(d time.Duration) string {
	switch d {
	case heartbeatInterval:
		return tickHeartbeat
	case maxConnectionLifetime:
		return tickLifetime
	default:
		return tickCatchUp
	}
}

// testConn は、テスト用の接続を 1 本作ります。
func testConn() *connection {
	return newConnection(1, testRequest)
}

// testEvent は、seq の位置の最小限の封筒です。payload を持つ形は sseTestEvent が返します。
func testEvent(seq rt.Sequence) rt.DeliveryEvent {
	return rt.DeliveryEvent{
		EventID: "evt-" + seq.String(), StreamID: "stream-1", Sequence: seq,
		Type: "sample.thing.created.v1", OccurredAt: sseTestOccurredAt, SchemaVersion: 1,
	}
}

// recordedMetrics は、rec へ計上する RealtimeMetrics を作ります。
func recordedMetrics(t *testing.T, rec *testkit.MetricRecorder) *otelmetrics.RealtimeMetrics {
	t.Helper()

	m, err := otelmetrics.NewRealtimeMetrics(rec.MeterProvider())
	require.NoError(t, err)

	return m
}

// metricPoints は、name に計上された点を「{label} value=値」の形で返します。未計上なら nil です。
func metricPoints(t *testing.T, rec *testkit.MetricRecorder, name string) []string {
	t.Helper()

	var (
		points []string
		found  bool
	)
	for line := range strings.Lines(rec.Render(t, "realtime.connections.duration_ms")) {
		if !strings.HasPrefix(line, "  ") {
			fields := strings.Fields(line)
			found = len(fields) > 1 && fields[1] == name

			continue
		}
		if found {
			points = append(points, strings.TrimSpace(line))
		}
	}

	return points
}

// requireClosed は、接続が既に閉じていることを確かめ、閉じた理由を返します。
func requireClosed(t *testing.T, conn *connection) string {
	t.Helper()

	select {
	case <-conn.quit:
		return conn.reason
	default:
		t.Fatal("接続が閉じていない")

		return ""
	}
}

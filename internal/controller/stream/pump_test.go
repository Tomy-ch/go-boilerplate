package stream

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	"go-boilerplate/pkg/xerrors"
)

var _ net.Error = timeoutError{}

// timeoutError は、Timeout() が true を返す net.Error です。
type timeoutError struct{}

// pumpStopped は、event と STOP の両方を積んだ接続を、conns 本ぶん順に pump へ渡します。
func pumpStopped(t *testing.T, reg *Registry, w *sseWriter, conns int) {
	t.Helper()

	for range conns {
		conn := testConn()
		conn.events <- testEvent(1)
		conn.closeWith(stopControl(), closeReasonRevoked)
		// 戻らない退行では期限で抜けさせ、読み手を待たせ続けない。
		ctx, cancel := context.WithTimeout(t.Context(), waitTimeout)
		reg.pump(ctx, conn, w)
		cancel()
	}
}

func TestRegistry_pump(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("buffer の event を書き、積まれた指示を送って終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn := testConn()
			conn.events <- testEvent(1)

			finished := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
				defer close(finished)
				w := newSSEWriter(res, writeDeadline)
				// handler goroutine では require を使えない（testifylint go-require）。
				if !assert.NoError(t, w.commit()) {
					return
				}
				reg.pump(r.Context(), conn, w)
			}))
			res := doStreamRequest(t, srv)
			t.Cleanup(func() { _ = res.Body.Close(); srv.Close() })
			r := bufio.NewReader(res.Body)

			assert.Equal(t, "id: 1\n", readLine(t, r))
			assert.Contains(t, readLine(t, r), `"sequence":"1"`)
			assert.Equal(t, "\n", readLine(t, r), "フレームは空行で終わること")

			conn.closeWith(stopControl(), closeReasonRevoked)

			assert.Equal(t, "event: control\n", readLine(t, r))
			<-finished
		})

		t.Run("指示が積まれていれば、buffer に event があっても指示だけを送って終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			// 優先が無ければ select が無作為に選ぶので、1 本では event が先に出ないことがある。
			const conns = 64

			body, err := captureSSE(t, func(w *sseWriter) error {
				pumpStopped(t, reg, w, conns)

				return nil
			})
			require.NoError(t, err)

			assert.Equal(t, conns, strings.Count(body, "event: control\n"))
			assert.NotContains(t, body, "id: ")
		})

		t.Run("heartbeat の周期で id を持たない comment を書く", func(t *testing.T) {
			t.Parallel()

			reg, _, sleeper := testRegistry(t, Settings{})
			conn := testConn()

			finished := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
				defer close(finished)
				w := newSSEWriter(res, writeDeadline)
				// handler goroutine では require を使えない（testifylint go-require）。
				if !assert.NoError(t, w.commit()) {
					return
				}
				reg.pump(r.Context(), conn, w)
			}))
			res := doStreamRequest(t, srv)
			t.Cleanup(func() { conn.close(closeReasonCanceled); _ = res.Body.Close(); srv.Close(); <-finished })
			r := bufio.NewReader(res.Body)

			sleeper.tick(t, tickHeartbeat)

			assert.Equal(t, ": heartbeat\n", readLine(t, r))
		})

		t.Run("寿命に達したら REAUTHENTICATE を送って終わる", func(t *testing.T) {
			t.Parallel()

			reg, _, sleeper := testRegistry(t, Settings{})
			conn := testConn()

			finished := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
				defer close(finished)
				w := newSSEWriter(res, writeDeadline)
				// handler goroutine では require を使えない（testifylint go-require）。
				if !assert.NoError(t, w.commit()) {
					return
				}
				reg.pump(r.Context(), conn, w)
			}))
			res := doStreamRequest(t, srv)
			t.Cleanup(func() { _ = res.Body.Close(); srv.Close() })
			r := bufio.NewReader(res.Body)

			sleeper.tick(t, tickLifetime)

			assert.Equal(t, "event: control\n", readLine(t, r))
			assert.Contains(t, readLine(t, r), "AUTH_REFRESH_REQUIRED")
			<-finished
			assert.Equal(t, closeReasonLifetime, conn.reason)
		})
	})
}

func TestRegistry_writeOrClose(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けていれば続ける", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn := testConn()

			assert.True(t, reg.writeOrClose(conn, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れは追いつけない client として閉じる", func(t *testing.T) {
			t.Parallel()

			reg, _, _ := testRegistry(t, Settings{})
			conn := testConn()

			assert.False(t, reg.writeOrClose(conn, timeoutError{}))
			assert.Equal(t, closeReasonSlowClient, conn.reason)
		})
	})
}

func TestRegistry_deliver(t *testing.T) {
	t.Parallel()

	const originTrace = "4bf92f3577b34da6a3ce929d0e0e4736"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出せたら継続し、起点 trace への link を持つ span と、発生からの時間を残す", func(t *testing.T) {
			t.Parallel()

			tf, recorded := observability.NewRecordingTracerFactory(t)
			rec := testkit.NewMetricRecorder(t)
			reg := NewRegistry(
				mock_ucrealtime.NewMockReplayer(gomock.NewController(t)), newFakeSleeper(),
				logging.NewTestLogger(t), tf,
				recordedMetrics(t, rec), &fakeFanoutHealth{}, Settings{},
			)
			conn := testConn()
			e := testEvent(1)
			e.OccurredAt = time.Now().Add(-time.Second)
			e.Origin = map[string]string{"traceparent": "00-" + originTrace + "-00f067aa0ba902b7-01"}

			var got bool
			earliest := time.Since(e.OccurredAt).Milliseconds()
			// ResponseRecorder は SetWriteDeadline を持たず書き込み前に失敗するため、実サーバーで走らせます。
			_, err := captureSSE(t, func(w *sseWriter) error {
				if err := w.commit(); err != nil {
					return err
				}
				got = reg.deliver(context.Background(), conn, w, e)

				return nil
			})
			latest := time.Since(e.OccurredAt).Milliseconds()
			require.NoError(t, err)
			assert.True(t, got)

			spans := recorded()
			require.Len(t, spans, 1)
			require.Len(t, spans[0].Links(), 1, "起点 command の trace へ link を張ること")
			assert.Equal(t, originTrace, spans[0].Links()[0].SpanContext.TraceID().String())
			latency := metricPoints(t, rec, "realtime.delivery.latency_ms")
			require.Len(t, latency, 1)
			assert.Contains(t, latency[0], "count=1 ")
			sum := rec.HistogramSum(t, "realtime.delivery.latency_ms")
			assert.GreaterOrEqual(t, sum, float64(earliest))
			assert.LessOrEqual(t, sum, float64(latest))
		})

		t.Run("起点 trace を持たない event は link 無しで配る", func(t *testing.T) {
			t.Parallel()

			tf, recorded := observability.NewRecordingTracerFactory(t)
			reg := NewRegistry(
				mock_ucrealtime.NewMockReplayer(gomock.NewController(t)), newFakeSleeper(),
				logging.NewTestLogger(t), tf,
				otelmetrics.NewNoopRealtimeMetrics(t), &fakeFanoutHealth{}, Settings{},
			)

			_, err := captureSSE(t, func(w *sseWriter) error {
				if err := w.commit(); err != nil {
					return err
				}
				assert.True(t, reg.deliver(context.Background(), testConn(), w, testEvent(1)))

				return nil
			})
			require.NoError(t, err)

			spans := recorded()
			require.Len(t, spans, 1)
			assert.Empty(t, spans[0].Links(), "伝搬が途切れた event は link 無しで済ませること")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出せなければ接続を閉じて継続しない", func(t *testing.T) {
			t.Parallel()

			reg, rec := recordedRegistry(t)
			conn := testConn()

			// ResponseRecorder は SetWriteDeadline を持たないので、書き込みが必ず失敗します。
			assert.False(t, reg.deliver(
				context.Background(), conn, newSSEWriter(httptest.NewRecorder(), writeDeadline), testEvent(1),
			))
			assert.NotEmpty(t, conn.reason)
			assert.Empty(t, metricPoints(t, rec, "realtime.delivery.latency_ms"), "届かなかった event の時間は残さないこと")
		})
	})
}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func Test_writeFailureReason(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れは追いつけない client として扱う", func(t *testing.T) {
			t.Parallel()

			got := writeFailureReason(xerrors.Wrap(timeoutError{}, "write sse frame"))

			assert.Equal(t, closeReasonSlowClient, got)
		})

		t.Run("それ以外は既に居ない client として扱う", func(t *testing.T) {
			t.Parallel()

			got := writeFailureReason(xerrors.Wrap(apperror.ErrUnavailable, "broken pipe"))

			assert.Equal(t, closeReasonClientGone, got)
		})
	})
}

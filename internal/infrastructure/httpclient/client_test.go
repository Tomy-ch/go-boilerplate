package httpclient_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/infrastructure/system"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingServer は、リクエスト回数を数えつつ固定ステータスを返すテストサーバを生成します。
func countingServer(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// retryProfile は、retry 検証用に最大 3 試行へ固定した Profile の Registry を返します。
func retryProfile() httpclient.Registry {
	p := httpclient.DefaultProfile()
	p.MaxAttempts = 3
	p.BaseBackoff = time.Millisecond
	p.MaxBackoff = 2 * time.Millisecond
	return httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"retry": p})
}

// newClient は、テスト用の substrate を生成します（plain transport / noop sleeper / noop metrics）。
func newClient(t *testing.T, registry httpclient.Registry) httpclient.Client {
	t.Helper()
	return httpclient.New(
		otelhttpclient.NewNoopHTTPClientTransport(t),
		clocktestkit.NewNoopSleeper(t),
		system.NewClock(),
		registry,
		otelmetrics.NewNoopHTTPClientMetrics(t),
	)
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を渡して構築すると非nilのClientを返す", func(t *testing.T) {
			t.Parallel()

			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				clocktestkit.NewNoopSleeper(t),
				system.NewClock(),
				httpclient.NewRegistry(nil),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)

			assert.NotNil(t, client)
		})
	})
}

func Test_client_Do_Send(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2xxはレスポンスとnilを返しボディを読み切る", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Trace", "ok")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			t.Cleanup(srv.Close)

			client := newClient(t, httpclient.NewRegistry(nil))
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "sample", srv.URL))

			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, []byte(`{"ok":true}`), resp.Body)
			assert.Equal(t, []string{"ok"}, resp.Header["X-Trace"])
		})

		t.Run("POSTのボディと冪等性キーがサーバへ伝搬する", func(t *testing.T) {
			t.Parallel()

			var gotBody []byte
			var gotKey string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotBody, _ = io.ReadAll(r.Body)
				gotKey = r.Header.Get("Idempotency-Key")
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)

			client := newClient(t, httpclient.NewRegistry(nil))
			_, err := client.Do(context.Background(), httpclient.NewRequest(
				httpclient.MethodPost(), "sample", srv.URL,
				httpclient.WithBody([]byte(`{"v":1}`)),
				httpclient.WithIdempotencyKey("key-123"),
			))

			require.NoError(t, err)
			assert.Equal(t, []byte(`{"v":1}`), gotBody)
			assert.Equal(t, "key-123", gotKey)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// ステータスコードごとに、apperror へ正規化しつつレスポンス本体も返すことを確認する。
		assertStatusMapped := func(t *testing.T, status int, want error) {
			t.Helper()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("error-body"))
			}))
			t.Cleanup(srv.Close)

			client := newClient(t, httpclient.NewRegistry(nil))
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "sample", srv.URL))

			require.ErrorIs(t, err, want)
			require.NotNil(t, resp)
			assert.Equal(t, status, resp.StatusCode)
			assert.Equal(t, []byte("error-body"), resp.Body)
		}

		t.Run("404はErrNotFoundでもレスポンスは返す", func(t *testing.T) {
			t.Parallel()
			assertStatusMapped(t, http.StatusNotFound, apperror.ErrNotFound)
		})

		t.Run("400はErrInvalidArgumentでもレスポンスは返す", func(t *testing.T) {
			t.Parallel()
			assertStatusMapped(t, http.StatusBadRequest, apperror.ErrInvalidArgument)
		})

		t.Run("429はErrTooManyRequestsでもレスポンスは返す", func(t *testing.T) {
			t.Parallel()
			assertStatusMapped(t, http.StatusTooManyRequests, apperror.ErrTooManyRequests)
		})

		t.Run("500はErrUnavailableでもレスポンスは返す", func(t *testing.T) {
			t.Parallel()
			assertStatusMapped(t, http.StatusInternalServerError, apperror.ErrUnavailable)
		})

		t.Run("transport失敗はErrUnavailableを返しレスポンスはnil", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			url := srv.URL
			srv.Close() // 先に閉じて接続不能にする

			client := newClient(t, httpclient.NewRegistry(nil))
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "sample", url))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
		})

		t.Run("ctxキャンセル済みはErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			client := newClient(t, httpclient.NewRegistry(nil))
			resp, err := client.Do(ctx, httpclient.NewRequest(httpclient.MethodGet(), "sample", srv.URL))

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, resp)
		})

		t.Run("不正なURLはErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			client := newClient(t, httpclient.NewRegistry(nil))
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "sample", "://invalid"))

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Nil(t, resp)
		})

		t.Run("ボディ読み取り中に接続が切れるとErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			// Content-Length を過大申告しつつ本文を途中で切って接続を閉じ、ボディ読み取りを失敗させる。
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hj, ok := w.(http.Hijacker)
				if !ok {
					return
				}
				conn, buf, err := hj.Hijack()
				if err != nil {
					return
				}
				_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello")
				_ = buf.Flush()
				_ = conn.Close()
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 1 // 再送させず readBody の失敗経路を単独で踏ませる
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"body": profile})

			client := newClient(t, registry)
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "body", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
		})

		t.Run("ボディ上限超過はErrUnavailableを返しレスポンスはnil", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("0123456789"))
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			profile.MaxResponseBytes = 4
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"tiny": profile})

			client := newClient(t, registry)
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "tiny", srv.URL))

			// 下流起因の応答異常なので HTTP 語彙は transport 失敗と同じ ErrUnavailable(503)。
			// 非 retry 化は RetryableOutcome が errResponseTooLarge を除外して担う。
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
		})
	})
}

// truncatingHijackServer は、Content-Length を過大申告しつつ本文を途中で切り接続を閉じる（毎回 readBody を
// 失敗させる真の read 失敗）テストサーバを、到達回数カウンタ付きで生成します。
func truncatingHijackServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func Test_client_Do_ResponseTooLarge(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限超過は決定的失敗なので1回しか試行しない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingLargeBodyServer(t)

			profile := httpclient.DefaultProfile()
			profile.MaxResponseBytes = 4
			profile.MaxAttempts = 3
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"tiny": profile})

			client := newClient(t, registry)
			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "tiny", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(1), hits.Load()) // GET でも retry されない
		})

		t.Run("上限超過を繰り返してもbreakerはopenしない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingLargeBodyServer(t)

			profile := httpclient.DefaultProfile()
			profile.MaxResponseBytes = 4
			profile.MaxAttempts = 1
			// 1 件の失敗で open する設定。上限超過が失敗計上されないことを、以降もサーバへ到達する事実で確認する。
			profile.Breaker = httpclient.BreakerConfig{
				FailureThreshold: 0.5,
				MinRequests:      1,
				OpenDuration:     time.Hour,
				HalfOpenProbes:   1,
			}
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"tiny": profile})
			client := newClient(t, registry)

			req := httpclient.NewRequest(httpclient.MethodGet(), "tiny", srv.URL)
			const rounds = 3
			for range rounds {
				_, err := client.Do(context.Background(), req)
				require.ErrorIs(t, err, apperror.ErrUnavailable)
			}

			// breaker が open していれば fail-fast でサーバへ到達しなくなる。全リクエストが到達＝open していない。
			assert.Equal(t, int32(rounds), hits.Load())
		})

		t.Run("5xxかつ上限超過ボディでもreadBodyが先勝ちしresp_nilでretryもopenもしない", func(t *testing.T) {
			t.Parallel()

			// attempt は status 分類より先に readBody を行うため、503 とボディ上限超過が同時に起きても
			// errResponseTooLarge が先勝ちして resp=nil になる（status(503) は観測されない）。
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("0123456789"))
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			profile.MaxResponseBytes = 4
			profile.MaxAttempts = 3
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			// 1 件の失敗で open する設定。上限超過が失敗計上されない（＝ breaker 非 open）ことも併せて固定する。
			profile.Breaker = httpclient.BreakerConfig{
				FailureThreshold: 0.5,
				MinRequests:      1,
				OpenDuration:     time.Hour,
				HalfOpenProbes:   1,
			}
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"tiny": profile})
			client := newClient(t, registry)

			req := httpclient.NewRequest(httpclient.MethodGet(), "tiny", srv.URL)
			resp, err := client.Do(context.Background(), req)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)                    // status(503) ではなく上限超過失敗が先勝ちするため resp は返らない
			assert.Equal(t, int32(1), hits.Load()) // 決定的失敗なので retry されない

			// breaker が open していれば 2 回目は fail-fast でサーバへ到達しない。到達＝ open していない。
			_, err = client.Do(context.Background(), req)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(2), hits.Load())
		})

		t.Run("真のread失敗は従来どおりリトライされる", func(t *testing.T) {
			t.Parallel()

			srv, hits := truncatingHijackServer(t)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 3
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			profile.RetryBudgetRatio = 100
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"read": profile})

			client := newClient(t, registry)
			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "read", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(3), hits.Load()) // 応答未取得の transport 失敗は retry 対象のまま
		})
	})
}

// countingLargeBodyServer は、上限超過用に固定ボディを返しつつ到達回数を数えるテストサーバを生成します。
func countingLargeBodyServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("0123456789"))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func Test_client_Do_Redirect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リダイレクトを追従せず3xxをErrUnavailableとして返す", func(t *testing.T) {
			t.Parallel()

			var redirectTargetHit atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/moved" {
					redirectTargetHit.Add(1)
					w.WriteHeader(http.StatusOK)
					return
				}
				w.Header().Set("Location", "/moved")
				w.WriteHeader(http.StatusFound)
			}))
			t.Cleanup(srv.Close)

			client := newClient(t, httpclient.NewRegistry(nil))
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "sample", srv.URL))

			// 非追従でも resp(Location 付き)は返り、非2xx契約どおり err は ErrUnavailable。
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusFound, resp.StatusCode)
			assert.Equal(t, []string{"/moved"}, resp.Header["Location"])
			assert.Equal(t, int32(0), redirectTargetHit.Load()) // 追従していない
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解釈できないLocationの中身をエラーの文に残さない", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "http://example.com/%zz?token=dummy-value")
				w.WriteHeader(http.StatusFound)
			}))
			t.Cleanup(srv.Close)

			client := newClient(t, httpclient.NewRegistry(nil))
			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "sample", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorContains(t, err, "failed to parse Location header")
			assert.NotContains(t, err.Error(), "dummy-value")
		})
	})
}

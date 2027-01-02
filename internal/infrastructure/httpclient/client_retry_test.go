package httpclient_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/internal/usecase/boundary/clock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_client_Do_MinimumAttempt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("MaxAttemptsが0でも最低1回試行しnil_nilを返さない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusOK)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 0
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"zero": profile})

			client := newClient(t, registry)
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "zero", srv.URL))

			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, int32(1), hits.Load())
		})
	})
}

func Test_client_Do_Retry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("503はMaxAttemptsまでリトライする", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)
			client := newClient(t, retryProfile())

			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "retry", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotNil(t, resp) // リトライ後 5xx でも resp は非nilで返る契約
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			assert.Equal(t, int32(3), hits.Load())
		})

		t.Run("4xxはリトライしない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusBadRequest)
			client := newClient(t, retryProfile())

			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "retry", srv.URL))

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, int32(1), hits.Load())
		})

		t.Run("AllowRetryなしのPOSTは503でも1回しか飛ばない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)
			client := newClient(t, retryProfile())

			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodPost(), "retry", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(1), hits.Load())
		})

		t.Run("AllowRetryと冪等性キーありのPOSTはリトライする", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)
			client := newClient(t, retryProfile())

			_, err := client.Do(context.Background(), httpclient.NewRequest(
				httpclient.MethodPost(), "retry", srv.URL,
				httpclient.WithRetry("key-1"),
			))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(3), hits.Load())
		})

		t.Run("1回目の応答の後に元の値を書き換えても再試行は同じ内容を送る", func(t *testing.T) {
			t.Parallel()

			var (
				mu       sync.Mutex
				received []string
				readErrs []error
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				mu.Lock()
				defer mu.Unlock()
				readErrs = append(readErrs, err)
				received = append(received, strings.Join(r.Header.Values("X-Tag"), ",")+"|"+string(body))
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)

			header := httpclient.Header{"X-Tag": {"v1"}}
			body := []byte("original")
			sleeper := mock_clock.NewMockSleeper(gomock.NewController(t))
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, time.Duration) error {
					header["X-Tag"][0] = "v2"
					copy(body, "CHANGED!")
					return nil
				}).Times(2)
			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				sleeper,
				system.NewClock(),
				retryProfile(),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)

			_, err := client.Do(context.Background(), httpclient.NewRequest(
				httpclient.MethodPut(), "retry", srv.URL, httpclient.WithHeader(header), httpclient.WithBody(body),
			))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			mu.Lock()
			defer mu.Unlock()
			for _, readErr := range readErrs {
				require.NoError(t, readErr)
			}
			assert.Equal(t, []string{"v1|original", "v1|original", "v1|original"}, received)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sleeperには呼び出し元ctx由来のctxを渡しキャンセル時はErrCanceledを返して直前のResponseを破棄する", func(t *testing.T) {
			t.Parallel()

			srv, _ := countingServer(t, http.StatusServiceUnavailable)

			type callerKey struct{}
			var sleptCallerValue any

			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, _ time.Duration) error {
					sleptCallerValue = ctx.Value(callerKey{})
					return context.Canceled
				}).AnyTimes()

			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				sleeper,
				system.NewClock(),
				retryProfile(),
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)

			callerCtx := context.WithValue(context.Background(), callerKey{}, "caller")
			resp, err := client.Do(callerCtx, httpclient.NewRequest(httpclient.MethodGet(), "retry", srv.URL))

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, resp)
			assert.Equal(t, "caller", sleptCallerValue)
		})
	})
}

func Test_client_Do_DestinationBlocked(t *testing.T) {
	t.Parallel()

	const ds httpclient.Downstream = "guarded"

	newGuardedClient := func(
		t *testing.T, sleeper clock.Sleeper, edit func(*httpclient.Profile),
	) (httpclient.Client, *testkit.SpanRecorder) {
		t.Helper()

		rec := testkit.NewSpanRecorder(t)
		profile := httpclient.DefaultProfile()
		profile.MaxAttempts = 3
		edit(&profile)

		return httpclient.New(
			otelhttpclient.NewHTTPClientTransport(rec.TracerProvider(), observability.NewTextMapPropagator()),
			sleeper,
			system.NewClock(),
			httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{ds: profile}),
			otelmetrics.NewNoopHTTPClientMetrics(t),
		), rec
	}

	attempts := func(rec *testkit.SpanRecorder) int {
		return strings.Count(rec.Render(), "kind=client")
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先の拒否ではない接続の失敗は、MaxAttemptsまでリトライする", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				panic(http.ErrAbortHandler) // 応答を返さずに接続を切る
			}))
			t.Cleanup(srv.Close)
			client, rec := newGuardedClient(t, clocktestkit.NewNoopSleeper(t), func(p *httpclient.Profile) {
				p.AllowPrivateNetwork = true
			})

			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), ds, srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, httpclient.ErrDestinationBlocked)
			assert.Equal(t, 3, attempts(rec))
		})

		t.Run("拒否された宛先へは待たずに1回で終わり、サーバーへ届かない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusOK)
			client, rec := newGuardedClient(t, mock_clock.NewMockSleeper(gomock.NewController(t)), func(p *httpclient.Profile) {
				p.AllowPrivateNetwork = false
			})

			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), ds, srv.URL))

			require.ErrorIs(t, err, httpclient.ErrDestinationBlocked)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
			assert.Equal(t, 1, attempts(rec))
			assert.Zero(t, hits.Load())
		})

		t.Run("拒否が続いてもbreakerはopenにならない", func(t *testing.T) {
			t.Parallel()

			srv, _ := countingServer(t, http.StatusOK)
			client, rec := newGuardedClient(t, mock_clock.NewMockSleeper(gomock.NewController(t)), func(p *httpclient.Profile) {
				p.AllowPrivateNetwork = false
				p.Breaker.MinRequests = 2
				p.Breaker.OpenDuration = time.Hour
			})
			req := httpclient.NewRequest(httpclient.MethodGet(), ds, srv.URL)

			_, err1 := client.Do(context.Background(), req)
			_, err2 := client.Do(context.Background(), req)
			_, err3 := client.Do(context.Background(), req)

			require.ErrorIs(t, err1, httpclient.ErrDestinationBlocked)
			require.ErrorIs(t, err2, httpclient.ErrDestinationBlocked)
			require.ErrorIs(t, err3, httpclient.ErrDestinationBlocked)
			assert.Equal(t, 3, attempts(rec))
		})
	})
}

func Test_client_Do_Backoff(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リトライごとのbackoffが指数cap内のfull_jitter範囲に収まる", func(t *testing.T) {
			t.Parallel()

			srv, _ := countingServer(t, http.StatusServiceUnavailable)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 4
			profile.BaseBackoff = 10 * time.Millisecond
			profile.MaxBackoff = time.Second
			profile.RetryBudgetRatio = 100 // budget で retry が絞られないよう十分に確保
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"retry": profile})

			var slept []time.Duration
			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, d time.Duration) error {
					slept = append(slept, d)
					return nil
				}).AnyTimes()

			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				sleeper,
				system.NewClock(),
				registry,
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)
			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "retry", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.Len(t, slept, 3) // MaxAttempts-1 回のリトライ
			for i, d := range slept {
				upperBound := min(profile.BaseBackoff<<i, profile.MaxBackoff)
				assert.GreaterOrEqual(t, d, time.Duration(0))
				assert.LessOrEqual(t, d, upperBound)
			}
		})
	})
}

func Test_client_Do_Deadline(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("overallデッドラインを超えるリトライは打ち切られMaxAttemptsに達しない", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 20
			// backoff は極小にして jitter の振れ幅を打ち切り判定に対して無視できるようにし、
			// 打ち切りは fake clock の固定 step（20s/サイクル）と overall deadline(60s) の関係のみで決まる。
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			profile.OverallTimeout = 60 * time.Second
			profile.PerAttemptTimeout = 10 * time.Second // 既定 3s より広く取り、実時間側を打ち切り要因から外す
			// retry budget が deadline より先に打ち切らないよう十分なトークンを与え、
			// 打ち切り要因を overall deadline に限定する。
			profile.RetryBudgetRatio = 10
			profile.Breaker.MinRequests = 1 << 30 // breaker は開かせない（DefaultProfile の閾値に依存させない）
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"retry": profile})

			// Sleep で fake 時刻を 20s/サイクル進める clock を注入し、打ち切りを注入 clock 基準の
			// canRetryWithin（overallDeadline 到達）のみに担わせる（jitter 非依存）。
			// overall(60s) / per-attempt(10s) の実時間 ctx タイマーは、fake sleep が実待機せず往復先も
			// httptest サーバのためテストが ms オーダーで完了し、発火しない。
			// 開始時刻は実時刻と混同しないよう遠未来に置く。
			fakeClock := clocktestkit.NewStepClock(time.Now().Add(time.Hour), 20*time.Second)
			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				fakeClock,
				fakeClock,
				registry,
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "retry", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			// 非nil が除外できるのは sleeper error 経路（resp=nil で return）だけで、breaker open は
			// 直前の resp を返すため弁別にならない（breaker 非関与は上の MinRequests が保証する）。
			// 打ち切りが canRetryWithin（deadline 到達）由来であることの弁別は下の hits 厳密一致が担う。
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			// 20s/step × 3 backoff で fakeNow がちょうど deadline(60s)に達し、hits は決定的に 4（jitter 非依存）。
			assert.Equal(t, int32(4), hits.Load())
		})
	})
}

func Test_client_Do_IdempotencyKeyOptions(t *testing.T) {
	t.Parallel()

	do := func(t *testing.T, opts ...httpclient.RequestOption) ([][]string, error) {
		t.Helper()
		var mu sync.Mutex
		var received [][]string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			received = append(received, r.Header.Values("Idempotency-Key"))
			mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		profile := httpclient.DefaultProfile()
		profile.MaxAttempts = 3
		profile.RetryBudgetRatio = 100 // budget で retry が絞られないよう確保
		client := newClient(t, httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"idem": profile}))

		_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodPost(), "idem", srv.URL, opts...))

		mu.Lock()
		defer mu.Unlock()
		return received, err
	}
	key, retry := httpclient.WithIdempotencyKey, httpclient.WithRetry
	header := func(name string, values ...string) httpclient.RequestOption {
		return httpclient.WithHeader(httpclient.Header{name: values})
	}

	assertSent := func(t *testing.T, wantKey string, wantAttempts int, opts ...httpclient.RequestOption) {
		t.Helper()
		received, err := do(t, opts...)
		require.ErrorIs(t, err, apperror.ErrUnavailable)
		require.Len(t, received, wantAttempts)
		for _, got := range received {
			assert.Equal(t, []string{wantKey}, got)
		}
	}
	assertRejected := func(t *testing.T, opts ...httpclient.RequestOption) {
		t.Helper()
		received, err := do(t, opts...)
		require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		assert.Empty(t, received)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーだけなら再試行しない", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k1", 1, key("k1"))
		})

		t.Run("WithRetryは同じキーで再試行する", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k1", 3, retry("k1"))
		})

		t.Run("WithRetryの後のキーが有効で再試行の許可は残る", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k2", 3, retry("k1"), key("k2"))
		})

		t.Run("キーの後のWithRetryのキーが有効で再試行する", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k1", 3, key("k2"), retry("k1"))
		})

		t.Run("WithRetryを重ねると後のキーが有効", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k2", 3, retry("k1"), retry("k2"))
		})

		t.Run("Headerの同名のキーよりWithRetryのキーが優先する", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k1", 3, retry("k1"), header("Idempotency-Key", "h"))
		})

		t.Run("Headerの複数の同名のキーは1つにまとまる", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k1", 3, header("Idempotency-Key", "h1", "h2"), retry("k1"))
		})

		t.Run("Headerの小文字の同名のキーよりオプションのキーが優先する", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "k1", 1, header("idempotency-key", "h"), key("k1"))
		})

		t.Run("Headerだけのキーはそのまま送り再試行しない", func(t *testing.T) {
			t.Parallel()
			assertSent(t, "h", 1, header("Idempotency-Key", "h"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("WithRetryの後の空のキーは送信せずErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			assertRejected(t, retry("k1"), key(""))
		})

		t.Run("キーの後の空のWithRetryは送信せずErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			assertRejected(t, key("k1"), retry(""))
		})

		t.Run("空白だけのキーは送信せずErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			assertRejected(t, key("   "))
		})
	})
}

func Test_client_Do_Budget(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("retry_budget枯渇後はリトライせず初回試行のみになる", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 2 // 1 リクエストあたり retry 1 回(=1トークン消費)
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			profile.RetryBudgetRatio = 0          // 補充しないため枯渇させやすい
			profile.Breaker.MinRequests = 1 << 30 // breaker は開かせない
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"bdg": profile})
			client := newClient(t, registry)

			req := httpclient.NewRequest(httpclient.MethodGet(), "bdg", srv.URL)

			// 初期トークン(=retryBudgetInitialTokens)を消費し切るまでリクエストを繰り返す。
			for range 2 {
				_, err := client.Do(context.Background(), req)
				require.ErrorIs(t, err, apperror.ErrUnavailable)
			}

			// 枯渇後の 1 リクエストは初回試行のみ（retry なし）。
			before := hits.Load()
			_, err := client.Do(context.Background(), req)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int32(1), hits.Load()-before)
		})
	})
}

func Test_client_Do_RetryAfter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Retry-Afterヘッダがあればバックオフより優先して待機する", func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 2
			profile.BaseBackoff = 10 * time.Millisecond
			profile.MaxBackoff = 20 * time.Millisecond // バックオフ上限より Retry-After(2s) が大きい
			profile.OverallTimeout = time.Hour
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"ra": profile})

			var slept []time.Duration
			ctrl := gomock.NewController(t)
			sleeper := mock_clock.NewMockSleeper(ctrl)
			sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, d time.Duration) error {
					slept = append(slept, d)
					return nil
				}).AnyTimes()

			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t),
				sleeper,
				system.NewClock(),
				registry,
				otelmetrics.NewNoopHTTPClientMetrics(t),
			)
			_, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "ra", srv.URL))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.Len(t, slept, 1)
			assert.Equal(t, 2*time.Second, slept[0]) // バックオフ(<=20ms)ではなく Retry-After(2s)
		})
	})
}

func Test_client_Do_Timeout(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("per-attemptタイムアウト超過はErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			// per-attempt タイムアウトでリクエスト context がキャンセルされるまでブロックするサーバ。
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				<-r.Context().Done()
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			// per-attempt は接続確立に十分な余裕を持たせる（短すぎるとサーバ到達前に発火し hits=0 で
			// フレークする）。overall とは大きく離し、per-attempt 単独の打ち切りを経過時間で分離検証する
			// （overall で打ち切られる構成だと per-attempt を外しても同じ ErrUnavailable が返り区別できない）。
			profile.PerAttemptTimeout = 200 * time.Millisecond
			profile.OverallTimeout = 5 * time.Second
			profile.MaxAttempts = 1
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"slow": profile})

			client := newClient(t, registry)
			start := time.Now()
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "slow", srv.URL))
			elapsed := time.Since(start)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
			assert.Equal(t, int32(1), hits.Load())
			// per-attempt(200ms) が打ち切り要因であることを、overall(5s) より大幅に短い経過時間で確認する
			// （上限は per-attempt の 10 倍・overall の半分未満に取り、負荷変動に耐える）。
			assert.Less(t, elapsed, 2*time.Second)
		})

		t.Run("overallタイムアウト超過はper-attempt発火前にErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			// overall タイムアウトでリクエスト context がキャンセルされるまでブロックするサーバ。
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				<-r.Context().Done()
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			// per-attempt ケースの対称形。overall は接続確立に十分な余裕を持たせ（短すぎるとサーバ到達前に
			// 発火し hits=0 でフレークする）、per-attempt とは大きく離して overall 単独の打ち切りを
			// 経過時間で分離検証する（MaxAttempts=1 のため retry は発生しない）。
			profile.OverallTimeout = 200 * time.Millisecond
			profile.PerAttemptTimeout = 5 * time.Second
			profile.MaxAttempts = 1
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"slow": profile})

			client := newClient(t, registry)
			start := time.Now()
			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "slow", srv.URL))
			elapsed := time.Since(start)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, resp)
			assert.Equal(t, int32(1), hits.Load())
			// overall(200ms) が打ち切り要因であることを、per-attempt(5s) より大幅に短い経過時間で確認する
			// （上限は overall の 10 倍・per-attempt の半分未満に取り、負荷変動に耐える）。
			assert.Less(t, elapsed, 2*time.Second)
		})
	})
}

package httpclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_client_Do_Breaker(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("連続失敗でbreakerがopenになり以降は即fail-fastする", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 1 // retry を無効化し breaker の挙動を単純化
			profile.Breaker = httpclient.BreakerConfig{
				FailureThreshold: 0.5,
				MinRequests:      2,
				OpenDuration:     time.Hour, // テスト中は half-open へ遷移させない
				HalfOpenProbes:   1,
			}
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"brk": profile})
			client := newClient(t, registry)

			req := httpclient.NewRequest(httpclient.MethodGet(), "brk", srv.URL)

			// MinRequests(2) 件の失敗で open する。
			_, err1 := client.Do(context.Background(), req)
			require.ErrorIs(t, err1, apperror.ErrUnavailable)
			_, err2 := client.Do(context.Background(), req)
			require.ErrorIs(t, err2, apperror.ErrUnavailable)

			hitsBeforeFastFail := hits.Load()

			// open 後はサーバへ到達せず即 fail-fast する。
			_, err3 := client.Do(context.Background(), req)
			require.ErrorIs(t, err3, apperror.ErrUnavailable)
			assert.Equal(t, hitsBeforeFastFail, hits.Load())
		})
	})
}

func Test_client_Do_BreakerAfterHealthyPeriod(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功が続いた後でも既定の設定では連続失敗10件でopenし以降はサーバへ到達しない", func(t *testing.T) {
			t.Parallel()

			var hits, failing atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				if failing.Load() == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			t.Cleanup(srv.Close)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 1
			profile.Breaker.OpenDuration = time.Hour // テスト中は half-open へ遷移させない
			client := newClient(t, httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"brk": profile}))
			req := httpclient.NewRequest(httpclient.MethodGet(), "brk", srv.URL)

			const successes, failuresToOpen = 100, 10
			for range successes {
				_, err := client.Do(context.Background(), req)
				require.NoError(t, err)
			}
			failing.Store(1)
			for range failuresToOpen + 5 {
				_, err := client.Do(context.Background(), req)
				require.ErrorIs(t, err, apperror.ErrUnavailable)
			}

			assert.Equal(t, int32(successes+failuresToOpen), hits.Load())
		})
	})
}

func Test_client_Do_BreakerReturnsLastResponse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("retry2回目でbreakerがopenでも直前のレスポンスを返す", func(t *testing.T) {
			t.Parallel()

			srv, hits := countingServer(t, http.StatusServiceUnavailable)

			profile := httpclient.DefaultProfile()
			profile.MaxAttempts = 2 // attempt1 で open させ attempt2 の allow=false を踏む
			profile.BaseBackoff = time.Millisecond
			profile.MaxBackoff = time.Millisecond
			profile.RetryBudgetRatio = 100 // budget で retry が絞られないよう確保
			profile.Breaker = httpclient.BreakerConfig{
				FailureThreshold: 0.5,
				MinRequests:      1,         // 1 件の失敗で即 open
				OpenDuration:     time.Hour, // attempt2 までに half-open へ遷移させない
				HalfOpenProbes:   1,
			}
			registry := httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"brk": profile})
			client := newClient(t, registry)

			resp, err := client.Do(context.Background(), httpclient.NewRequest(httpclient.MethodGet(), "brk", srv.URL))

			// attempt1 の 503 で open。attempt2 は allow=false だが直前 resp を返す。
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			assert.Equal(t, int32(1), hits.Load()) // attempt2 はサーバへ到達しない
		})
	})
}

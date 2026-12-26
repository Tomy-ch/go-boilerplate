package httpclient_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfile_WithFixedAuthority(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定の発行先だけに指定したHostを送る", func(t *testing.T) {
			t.Parallel()
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				assert.Equal(t, "localhost:2014", r.Host)
				assert.Equal(t, "/token", r.URL.Path)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)
			endpoint := srv.URL + "/token"
			profile := httpclient.DefaultProfile().WithFixedAuthority(endpoint, "localhost:2014")
			client := newClient(t, httpclient.NewRegistry(map[httpclient.Downstream]httpclient.Profile{"issuer": profile}))

			res, err := client.Do(t.Context(), httpclient.NewRequest(httpclient.MethodPost(), "issuer", endpoint))
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, res.StatusCode)
			_, err = client.Do(t.Context(), httpclient.NewRequest(httpclient.MethodPost(), "issuer", srv.URL+"/other"))
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, int32(1), hits.Load())
		})
	})
}

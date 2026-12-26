package testkit

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// post は、受信口の path へ body を送り、応答の状態コードを返します。
func post(t *testing.T, r *OTLPReceiver, path, body string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, r.URL()+path, strings.NewReader(body))
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	return res.StatusCode
}

func TestNewOTLPReceiver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動直後は届いたパスが無い", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, NewOTLPReceiver(t).Paths())
		})
	})
}

func TestOTLPReceiver_URL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返したURLへの送信に200を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, http.StatusOK, post(t, NewOTLPReceiver(t), "/v1/traces", ""))
		})
	})
}

func TestOTLPReceiver_Paths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("届いたパスを重複なく昇順で返す", func(t *testing.T) {
			t.Parallel()

			r := NewOTLPReceiver(t)
			post(t, r, "/v1/traces", "")
			post(t, r, "/v1/logs", "")
			post(t, r, "/v1/traces", "")

			assert.Equal(t, []string{"/v1/logs", "/v1/traces"}, r.Paths())
		})
	})
}

func TestOTLPReceiver_PathsContaining(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文に含むパスだけを昇順で返す", func(t *testing.T) {
			t.Parallel()

			r := NewOTLPReceiver(t)
			post(t, r, "/v1/traces", "service=a")
			post(t, r, "/v1/metrics", "service=a")
			post(t, r, "/v1/logs", "service=b")

			assert.Equal(t, []string{"/v1/metrics", "/v1/traces"}, r.PathsContaining("service=a"))
		})
	})
}

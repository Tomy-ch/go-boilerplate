package httpclient

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Request_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須項目が揃っていればnilを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{downstream: "sample", method: MethodGet(), url: "http://example.com"}

			require.NoError(t, req.validate())
		})

		t.Run("AllowRetryありでも冪等性キーがあればnilを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{
				downstream:     "sample",
				method:         MethodPost(),
				url:            "http://example.com",
				allowRetry:     true,
				idempotencyKey: "key-1",
			}

			require.NoError(t, req.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Downstreamが空ならerrDownstreamRequiredを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{downstream: "", method: MethodGet(), url: "http://example.com"}

			require.ErrorIs(t, req.validate(), errDownstreamRequired)
		})

		t.Run("Methodがゼロ値ならerrMethodRequiredを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{downstream: "sample", method: Method{}, url: "http://example.com"}

			require.ErrorIs(t, req.validate(), errMethodRequired)
		})

		t.Run("AllowRetryありで冪等性キーが空ならerrIdempotencyKeyRequiredを返す", func(t *testing.T) {
			t.Parallel()

			req := &Request{
				downstream: "sample",
				method:     MethodPost(),
				url:        "http://example.com",
				allowRetry: true,
			}

			require.ErrorIs(t, req.validate(), errIdempotencyKeyRequired)
		})

		t.Run("WithRetryの空白だけのキーはerrIdempotencyKeyInvalidを返す", func(t *testing.T) {
			t.Parallel()

			req := NewRequest(MethodPost(), "sample", "http://example.com", WithRetry("   "))

			require.ErrorIs(t, req.validate(), errIdempotencyKeyInvalid)
		})

		t.Run("WithIdempotencyKeyの前に空白があるキーはerrIdempotencyKeyInvalidを返す", func(t *testing.T) {
			t.Parallel()

			req := NewRequest(MethodPost(), "sample", "http://example.com", WithIdempotencyKey(" k1"))

			require.ErrorIs(t, req.validate(), errIdempotencyKeyInvalid)
		})

		t.Run("後に指定した不正なキーで上書きするとerrIdempotencyKeyInvalidを返す", func(t *testing.T) {
			t.Parallel()

			req := NewRequest(MethodPost(), "sample", "http://example.com", WithRetry("k1"), WithIdempotencyKey("a\nb"))

			require.ErrorIs(t, req.validate(), errIdempotencyKeyInvalid)
		})
	})
}

func Test_isValidIdempotencyKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUIDは有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("0193e1f2-7c1a-7000-8000-000000000001"))
		})

		t.Run("途中の空白は有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("a b"))
		})

		t.Run("途中のタブは有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("a\tb"))
		})

		t.Run("非ASCIIの文字は有効", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isValidIdempotencyKey("注文-1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空文字は無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey(""))
		})

		t.Run("空白だけなら無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey(" "))
		})

		t.Run("前に空白があると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey(" k1"))
		})

		t.Run("後に空白があると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("k1 "))
		})

		t.Run("前にタブがあると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("\tk1"))
		})

		t.Run("後に全角の空白があると無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("k1\u3000"))
		})

		t.Run("改行を含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\nb"))
		})

		t.Run("制御文字の下限のNULを含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\x00b"))
		})

		t.Run("制御文字の上限の0x1Fを含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\x1fb"))
		})

		t.Run("DELを含むと無効", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isValidIdempotencyKey("a\x7fb"))
		})
	})
}

// Test_buildRequest は、自前型 Request から net/http のリクエストが正しく組み立つことを検証します。
func Test_buildRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("method・URL・header・body・冪等性キーを反映して net/http.Request を組み立てる", func(t *testing.T) {
			t.Parallel()

			req := &Request{
				downstream:     "sample",
				method:         MethodPost(),
				url:            "http://example.com/charge",
				header:         Header{"Content-Type": {"application/json"}},
				body:           []byte(`{"v":1}`),
				idempotencyKey: "key-123",
			}

			httpReq, err := buildRequest(context.Background(), req)

			require.NoError(t, err)
			require.NotNil(t, httpReq)
			assert.Equal(t, http.MethodPost, httpReq.Method)
			assert.Equal(t, "http://example.com/charge", httpReq.URL.String())
			assert.Equal(t, "application/json", httpReq.Header.Get("Content-Type"))
			assert.Equal(t, "key-123", httpReq.Header.Get("Idempotency-Key"))

			body, err := io.ReadAll(httpReq.Body)
			require.NoError(t, err)
			assert.Equal(t, []byte(`{"v":1}`), body)
		})
	})
}

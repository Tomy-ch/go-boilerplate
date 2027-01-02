package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/logging"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unwrappableWriter は、内側の http.ResponseWriter を公開するテスト用のラッパーです。
type unwrappableWriter struct {
	http.ResponseWriter
}

func TestIsSignInPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("開始パスと一致する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, IsSignInPath("/v1/sign-ins"))
		})
		t.Run("継続パスと一致する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, IsSignInPath("/v1/sign-ins/challenges"))
		})
		t.Run("似た接頭辞を持つ別のパスは一致しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, IsSignInPath("/v1/sign-ins-example"))
		})
	})
}

func TestRequestURIForLog(t *testing.T) {
	t.Parallel()

	red := redaction.New([]string{"credential"})
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("開始操作ではURIにクエリを残さない", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/sign-ins?unexpected=synthetic-value", nil)
			assert.Equal(t, "/v1/sign-ins", RequestURIForLog(req, red))
		})
		t.Run("通常操作の非機密クエリはURIに残す", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ordinary?q=visible", nil)
			assert.Equal(t, "/ordinary?q=visible", RequestURIForLog(req, red))
		})
	})
}

func TestQueryParamsForLog(t *testing.T) {
	t.Parallel()

	e := echo.New()
	red := redaction.New([]string{"credential"})
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("継続操作ではクエリの記録項目を返さない", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/sign-ins/challenges?unexpected=synthetic-value", nil)
			assert.Nil(t, QueryParamsForLog(e.NewContext(req, httptest.NewRecorder()), red))
		})
		t.Run("通常操作の非機密クエリは記録できる", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ordinary?q=visible", nil)
			assert.Equal(t, []string{"visible"}, QueryParamsForLog(e.NewContext(req, httptest.NewRecorder()), red)["q"])
		})
	})
}

// Unwrap は、包んでいる http.ResponseWriter を返します。
func (w *unwrappableWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestExtractPathParams(t *testing.T) {
	t.Parallel()

	e := echo.New()
	newCtx := func() *echo.Context {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/users/123/books/abc", nil)
		return e.NewContext(req, httptest.NewRecorder())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスパラメータがない場合は空マップを返す", func(t *testing.T) {
			t.Parallel()
			got := ExtractPathParams(newCtx())
			require.NotNil(t, got)
			assert.Empty(t, got)
		})

		t.Run("パスパラメータがある場合は全て抽出される", func(t *testing.T) {
			t.Parallel()
			c := newCtx()
			c.SetPathValues(echo.PathValues{
				{Name: "user_id", Value: "123"},
				{Name: "book_id", Value: "abc"},
			})

			got := ExtractPathParams(c)
			require.Len(t, got, 2)
			assert.Equal(t, "123", got["user_id"])
			assert.Equal(t, "abc", got["book_id"])
		})
	})
}

func Test_extractQueryParams(t *testing.T) {
	t.Parallel()

	e := echo.New()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クエリが無い場合は空マップを返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/path", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			got := extractQueryParams(c)
			require.NotNil(t, got)
			assert.Empty(t, got)
		})

		t.Run("複数値クエリを正しくコピーして返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/path?foo=1&foo=2&bar=x", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			got := extractQueryParams(c)
			require.NotNil(t, got)
			assert.Equal(t, []string{"1", "2"}, got["foo"])
			assert.Equal(t, []string{"x"}, got["bar"])
		})
	})
}

func TestBuildHTTPRequestLogInput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リクエストの主要フィールドが入力構造体に詰め直される", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/users/123?q=v", nil)
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			req.Header.Set("User-Agent", "test-agent")
			req.Host = "example.com"
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.SetPath("/users/:id")
			c.SetPathValues(echo.PathValues{{Name: "id", Value: "123"}})

			got := BuildHTTPRequestLogInput(c, logging.EventTypeError, redaction.Redactor{})

			assert.Equal(t, logging.EventTypeError, got.EventType)
			assert.Equal(t, http.MethodPost, got.Method)
			assert.Equal(t, "/users/:id", got.Path)
			assert.Equal(t, "/users/123?q=v", got.URI)
			assert.Equal(t, "example.com", got.Host)
			assert.Equal(t, "http", got.Scheme)
			assert.Equal(t, "test-agent", got.UserAgent)
			assert.Equal(t, echo.MIMEApplicationJSON, got.ContentType)
			assert.Equal(t, map[string]string{"id": "123"}, got.PathParams)
			assert.Equal(t, []string{"v"}, got.QueryParams["q"])
			assert.False(t, got.EventAt.IsZero())
		})

		t.Run("秘匿対象のqueryはURIとQueryParamsの両方で値が置き換わる", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s?ticket=raw-secret&after=1", nil)
			c := e.NewContext(req, httptest.NewRecorder())

			got := BuildHTTPRequestLogInput(c, logging.EventTypeError, redaction.New([]string{"ticket"}))

			assert.Equal(t, "/v1/streams/s?ticket="+redaction.RedactedValue+"&after=1", got.URI)
			assert.Equal(t, []string{redaction.RedactedValue}, got.QueryParams["ticket"])
			assert.Equal(t, []string{"1"}, got.QueryParams["after"])
		})
	})
}

func TestResponseOf(t *testing.T) {
	t.Parallel()

	e := echo.New()
	newCtx := func() *echo.Context {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/path", nil)
		return e.NewContext(req, httptest.NewRecorder())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("レスポンスライタを包むミドルウェアがあってもEchoのレスポンスへ辿れる", func(t *testing.T) {
			t.Parallel()

			c := newCtx()
			inner := ResponseOf(c)
			require.NotNil(t, inner)

			c.SetResponse(&unwrappableWriter{ResponseWriter: c.Response()})

			assert.Same(t, inner, ResponseOf(c))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Echoのレスポンスへ辿れないライタの場合はnilを返す", func(t *testing.T) {
			t.Parallel()

			c := newCtx()
			c.SetResponse(httptest.NewRecorder())

			assert.Nil(t, ResponseOf(c))
		})
	})
}

func TestRecordOnCompletion(t *testing.T) {
	t.Parallel()

	newRes := func(t *testing.T) *echo.Response {
		t.Helper()

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/path", nil)
		res := ResponseOf(echo.New().NewContext(req, httptest.NewRecorder()))
		require.NotNil(t, res)

		return res
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数回に分けて書いても戻った時点で1回だけ呼ぶ", func(t *testing.T) {
			t.Parallel()

			res, calls := newRes(t), 0
			done := RecordOnCompletion(res, func() { calls++ })

			for range 3 {
				_, err := res.Write([]byte("chunk"))
				require.NoError(t, err)
			}
			assert.Zero(t, calls)

			done()
			assert.Equal(t, 1, calls)

			_, err := res.Write([]byte("late"))
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
		})

		t.Run("未送信で戻れば後の最初の書き込みで1回だけ呼ぶ", func(t *testing.T) {
			t.Parallel()

			res, statuses := newRes(t), []int{}
			RecordOnCompletion(res, func() { statuses = append(statuses, res.Status) })()
			assert.Empty(t, statuses)

			res.WriteHeader(http.StatusInternalServerError)
			for range 2 {
				_, err := res.Write([]byte("error"))
				require.NoError(t, err)
			}

			assert.Equal(t, []int{http.StatusInternalServerError}, statuses)
		})

		t.Run("本文の無い204でも戻った時点で呼ぶ", func(t *testing.T) {
			t.Parallel()

			res, calls := newRes(t), 0
			done := RecordOnCompletion(res, func() { calls++ })
			res.WriteHeader(http.StatusNoContent)
			assert.Zero(t, calls)
			done()

			assert.Equal(t, 1, calls)
		})

		t.Run("本文の無い304でも戻った時点で呼ぶ", func(t *testing.T) {
			t.Parallel()

			res, calls := newRes(t), 0
			done := RecordOnCompletion(res, func() { calls++ })
			res.WriteHeader(http.StatusNotModified)
			assert.Zero(t, calls)
			done()

			assert.Equal(t, 1, calls)
		})

		t.Run("Flushだけで送信した応答でも戻った時点で呼ぶ", func(t *testing.T) {
			t.Parallel()

			res, calls := newRes(t), 0
			done := RecordOnCompletion(res, func() { calls++ })
			res.Flush()
			assert.Zero(t, calls)
			done()

			assert.Equal(t, 1, calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も書かれなければ呼ばない", func(t *testing.T) {
			t.Parallel()

			calls := 0
			RecordOnCompletion(newRes(t), func() { calls++ })()

			assert.Zero(t, calls)
		})

		t.Run("戻った後にヘッダーだけ送られた応答では呼ばない", func(t *testing.T) {
			t.Parallel()

			res, calls := newRes(t), 0
			RecordOnCompletion(res, func() { calls++ })()
			res.WriteHeader(http.StatusInternalServerError)

			assert.Zero(t, calls)
		})

		t.Run("送信した後にpanicしても1回呼びpanicを伝播する", func(t *testing.T) {
			t.Parallel()

			res, calls := newRes(t), 0

			assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
				defer RecordOnCompletion(res, func() { calls++ })()
				_, err := res.Write([]byte("chunk"))
				require.NoError(t, err)
				assert.Zero(t, calls)
				panic(http.ErrAbortHandler)
			})
			assert.Equal(t, 1, calls)
		})
	})
}

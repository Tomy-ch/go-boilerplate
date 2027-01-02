package errorhandler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/handler/testkit/testspan"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubDetailPolicy は、details ゲートのテスト用に許可/拒否を固定する DetailPolicy スタブです。
type stubDetailPolicy struct{ allow bool }

// stubAllowPolicy は、Allow ヘッダーの解決結果を固定する AllowPolicy スタブです。
type stubAllowPolicy struct{ allow string }

// badWriter は書き込み時にエラーを返すテスト用の http.ResponseWriter 実装です。
type badWriter struct {
	header       http.Header
	wroteHeaders []int
}

func (s stubDetailPolicy) Allows(*http.Request) bool { return s.allow }

func (s stubAllowPolicy) Allow(*http.Request) string { return s.allow }

func (b *badWriter) Header() http.Header {
	if b.header == nil {
		b.header = make(http.Header)
	}
	return b.header
}

func (b *badWriter) Write([]byte) (int, error) { return 0, xerrors.New("write failed") }

func (b *badWriter) WriteHeader(statusCode int) { b.wroteHeaders = append(b.wroteHeaders, statusCode) }

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("apperrorをHTTPステータスへ変換する本ハンドラが設定される", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			z := logging.NewTestLogger(t)
			obsCfg := config.NewObservabilityConfig(config.MockConfigForTest(t))
			lf := logging.NewTestLogFieldBuilder(t)

			New(e, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), z, lf, obsCfg)
			require.NotNil(t, e.HTTPErrorHandler)

			// echo 既定ハンドラは apperror を解釈しないため、ErrNotFound を 404 へ写像することで
			// 本ハンドラが設定されたことを挙動で確認する。
			rec := httptest.NewRecorder()
			c := e.NewContext(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/t", nil), rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()
			e.HTTPErrorHandler(c, apperror.ErrNotFound)
			assert.Equal(t, http.StatusNotFound, rec.Code)
		})
	})
}

func Test_newHTTPErrorHandler(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一般エラーが500レスポンスとして書き出される", func(t *testing.T) {
			t.Parallel()
			z := logging.NewTestLogger(t)
			obsCfg := config.NewObservabilityConfig(config.MockConfigForTest(t))
			lf := logging.NewTestLogFieldBuilder(t)
			handler := newHTTPErrorHandler(NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), z, lf, obsCfg)

			e := echo.New()
			ctx := context.Background()

			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/new", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			handler(c, xerrors.New("some error"))

			assert.Equal(t, http.StatusInternalServerError, rec.Code)

			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

			code, ok := got["code"].(string)
			require.True(t, ok)
			// 一般エラーは内部エラーコードへ正規化される。
			assert.Equal(t, response.NewHTTPErrorFromAppError(nil).Code, code)

			requestID, ok := got["requestId"].(string)
			require.True(t, ok)
			// リクエストIDミドルウェア未経由のため空だが、文字列フィールドとして必ず出力される。
			assert.Empty(t, requestID)
		})
	})
}

func Test_handleHTTPError(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	obsCfg := config.NewObservabilityConfig(cfg)
	lf := logging.NewTestLogFieldBuilder(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("レスポンス書き込みとログ出力が行われる", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			handleHTTPError(
				c, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), logger, lf, obsCfg, xerrors.New("boom"),
			)

			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			assert.Equal(t, 1, observed.FilterMessage("errorhandler.server_error").Len())
		})

		t.Run("Policiesのredactがエラーログに届きqueryの資格情報が秘匿される", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s?ticket=raw-secret", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			handleHTTPError(
				c, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.New([]string{"ticket"})),
				logger, lf, obsCfg, xerrors.New("boom"),
			)

			entries := observed.FilterMessage("errorhandler.server_error").All()
			require.Len(t, entries, 1)
			raw, err := json.Marshal(entries[0].ContextMap())
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "raw-secret")
			assert.Equal(t, "/v1/streams/s?ticket="+redaction.RedactedValue, entries[0].ContextMap()[logging.URIKey])
		})

		t.Run("405はAllowPolicyが解決した許可メソッドをAllowヘッダーとして返す", func(t *testing.T) {
			t.Parallel()

			logger, _ := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			handleHTTPError(
				c,
				NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{allow: "OPTIONS, GET"}, redaction.Redactor{}),
				logger,
				lf,
				obsCfg,
				echo.ErrMethodNotAllowed,
			)

			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.Equal(t, "OPTIONS, GET", rec.Header().Get(echo.HeaderAllow))
		})

		t.Run("レスポンス送出済みの405はAllowヘッダーもボディも書かない", func(t *testing.T) {
			t.Parallel()

			logger, _ := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()
			c.Response().WriteHeader(http.StatusOK)

			handleHTTPError(
				c,
				NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{allow: "OPTIONS, GET"}, redaction.Redactor{}),
				logger,
				lf,
				obsCfg,
				echo.ErrMethodNotAllowed,
			)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, rec.Header().Get(echo.HeaderAllow))
			assert.Empty(t, rec.Body.String())
		})

		t.Run("レスポンス送出済みでもエラーログは出力される", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()
			c.Response().WriteHeader(http.StatusOK)

			handleHTTPError(
				c,
				NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{allow: "OPTIONS, GET"}, redaction.Redactor{}),
				logger,
				lf,
				obsCfg,
				echo.ErrMethodNotAllowed,
			)

			assert.Equal(t, 1, observed.FilterMessage("errorhandler.client_error").Len())
		})

		t.Run("405以外はAllowPolicyが値を持っていてもAllowヘッダーを返さない", func(t *testing.T) {
			t.Parallel()

			logger, _ := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			handleHTTPError(
				c,
				NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{allow: "OPTIONS, GET"}, redaction.Redactor{}),
				logger,
				lf,
				obsCfg,
				echo.ErrNotFound,
			)

			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Empty(t, rec.Header().Get(echo.HeaderAllow))
		})

		t.Run("details付きエラーはpolicyが拒否するとwireから落ちるがログには残る", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			metaErr := apperror.WithDetails(xerrors.Wrap(apperror.ErrValidation, "invalid"), "firstName")
			handleHTTPError(c, NewPolicies(stubDetailPolicy{allow: false}, stubAllowPolicy{}, redaction.Redactor{}), logger, lf, obsCfg, metaErr)

			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			_, hasDetails := got["details"]
			assert.False(t, hasDetails)

			entries := observed.FilterMessage("errorhandler.client_error").All()
			require.Len(t, entries, 1)
			assert.Contains(t, entries[0].ContextMap()[logging.ErrorDetailsKey], "firstName")
		})

		t.Run("details付きエラーはpolicyが許可するとwireにdetailsが載る", func(t *testing.T) {
			t.Parallel()

			logger := logging.NewTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			metaErr := apperror.WithDetails(xerrors.Wrap(apperror.ErrValidation, "invalid"), "firstName")
			handleHTTPError(c, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), logger, lf, obsCfg, metaErr)

			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, []any{"firstName"}, got["details"])
		})

		t.Run("二重呼び出しでもレスポンスボディもエラーログも1つだけ書かれる", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			handleHTTPError(
				c, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), logger, lf, obsCfg, xerrors.New("boom"),
			)
			handleHTTPError(
				c, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), logger, lf, obsCfg, xerrors.New("boom"),
			)

			assert.Equal(t, http.StatusInternalServerError, rec.Code)

			dec := json.NewDecoder(rec.Body)
			var first map[string]any
			require.NoError(t, dec.Decode(&first))
			assert.False(t, dec.More())
			assert.Equal(t, 1, observed.FilterMessage("errorhandler.server_error").Len())
		})

		t.Run("リカバリ済みパニックの場合、500レスポンスは書かれるがログ出力は抑止される", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/h", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()
			ctxhelper.SetRecoveredToEcho(c, true)

			handleHTTPError(
				c, NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}), logger, lf, obsCfg, xerrors.New("boom"),
			)

			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, response.NewHTTPErrorFromAppError(nil).Code, got["code"])
			assert.Equal(t, 0, observed.Len())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き込み失敗時もqueryを秘匿したエラーログ出力と500セットが行われる", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			bw := &badWriter{}

			e := echo.New()
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/h2?ticket=raw-secret", nil)
			c := e.NewContext(req, bw)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()

			handleHTTPError(
				c,
				NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.New([]string{"ticket"})),
				logger,
				lf,
				obsCfg,
				xerrors.New("boom2"),
			)

			assert.Equal(t, []int{http.StatusInternalServerError}, bw.wroteHeaders)
			entries := observed.FilterMessage("failed to write error response").All()
			require.Len(t, entries, 1)
			raw, err := json.Marshal(entries[0].ContextMap())
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "raw-secret")
			assert.Equal(t, "/h2?ticket="+redaction.RedactedValue, entries[0].ContextMap()[logging.URIKey])
		})

		t.Run("書き込み失敗時にレスポンスへ辿れず未commit扱いの場合、JSON送出の422に続けてフォールバックの500が書かれる", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)

			bw := &badWriter{}

			e := echo.New()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/h3", nil)
			c := e.NewContext(req, bw)
			c, end := testspan.StartTestSpanForEcho(t, c)
			defer end()
			c.SetResponse(bw)

			handleHTTPError(
				c,
				NewPolicies(stubDetailPolicy{allow: true}, stubAllowPolicy{}, redaction.Redactor{}),
				logger,
				lf,
				obsCfg,
				xerrors.Wrap(apperror.ErrValidation, "invalid"),
			)

			assert.Equal(t, []int{http.StatusUnprocessableEntity, http.StatusInternalServerError}, bw.wroteHeaders)
			assert.Equal(t, 1, observed.FilterMessage("failed to write error response").Len())
			assert.Equal(t, 0, observed.FilterMessage("errorhandler.client_error").Len())
		})
	})
}

func TestNewPolicies(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("detailとallowとredactの3つを保持したPoliciesを返す", func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/s", nil)

			p := NewPolicies(
				stubDetailPolicy{allow: true}, stubAllowPolicy{allow: "OPTIONS, GET"}, redaction.New([]string{"ticket"}),
			)

			assert.True(t, p.detail.Allows(req))
			assert.Equal(t, "OPTIONS, GET", p.allow.Allow(req))
			assert.Equal(t, "/v1/streams/s?ticket="+redaction.RedactedValue, p.redact.URI("/v1/streams/s?ticket=raw"))
		})
	})
}

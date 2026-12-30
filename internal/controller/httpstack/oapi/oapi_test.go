package oapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/httpstack/bodylimit"
	"go-boilerplate/internal/controller/httpstack/oapi/auth"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	mock_auth "go-boilerplate/internal/usecase/boundary/auth/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// testSpec は、security の 3 つの形（完全保護 / 完全公開 / 任意認証）を 1 本ずつ持つ spec。
// 任意認証は本番 spec にまだ存在しないため、ここで宣言して実際のバリデーションパイプラインへ通す。
const testSpec = `
openapi: 3.0.3
info:
  title: fail-closed test
  version: 1.0.0
paths:
  /protected:
    get:
      operationId: getProtected
      security:
        - BearerAuth: []
      responses:
        "200":
          description: ok
  /public:
    get:
      operationId: getPublic
      security: []
      responses:
        "200":
          description: ok
  /optional:
    get:
      operationId: getOptional
      security:
        - BearerAuth: []
        - {}
      responses:
        "200":
          description: ok
components:
  securitySchemes:
    BearerAuth:
      type: http
      scheme: bearer
`

// bodyTestSpec は、本文を受ける operation を、通常の経路とサインインの経路に 1 本ずつ持つ spec。
const bodyTestSpec = `
openapi: 3.0.3
info:
  title: body limit test
  version: 1.0.0
paths:
  /messages:
    post:
      operationId: postMessages
      security: []
      requestBody: &body
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [text]
              properties:
                text:
                  type: string
      responses: &responses
        "200":
          description: ok
  /v1/sign-ins:
    post:
      operationId: postSignIns
      security: []
      requestBody: *body
      responses: *responses
`

// authnStub は、Authenticate / Resolve の結果を宣言してから本物の authFunc を組み立てるための指定。
type authnStub struct {
	authenticateErr error
	resolveErr      error
}

func newTestAuthFunc(t *testing.T, stub authnStub) openapi3filter.AuthenticationFunc {
	t.Helper()

	ctrl := gomock.NewController(t)
	authenticator := mock_auth.NewMockAuthenticator(ctrl)
	resolver := mock_auth.NewMockIdentityResolver(ctrl)

	authn, err := authbd.New("user-john-doe", authbd.IssuerMock, nil, nil)
	require.NoError(t, err)

	switch {
	case stub.authenticateErr != nil:
		authenticator.EXPECT().Authenticate(gomock.Any(), gomock.Any()).
			Return(nil, stub.authenticateErr).AnyTimes()
	case stub.resolveErr != nil:
		authenticator.EXPECT().Authenticate(gomock.Any(), gomock.Any()).Return(authn, nil).AnyTimes()
		resolver.EXPECT().Resolve(gomock.Any(), gomock.Any()).Return(nil, stub.resolveErr).AnyTimes()
	default:
		authenticator.EXPECT().Authenticate(gomock.Any(), gomock.Any()).Return(authn, nil).AnyTimes()
		resolver.EXPECT().Resolve(gomock.Any(), gomock.Any()).Return(authn, nil).AnyTimes()
	}

	fn, err := auth.NewAuthenticator(authenticator, resolver, nil)
	require.NoError(t, err)
	return fn
}

// serveTestSpec は、合成 spec のミドルウェアへ 1 リクエスト通し、ステータスとハンドラ到達の有無を返す。
func serveTestSpec(t *testing.T, stub authnStub, path, authorization string) (int, bool) {
	t.Helper()

	loader := openapi3.NewLoader()
	spec, err := loader.LoadFromData([]byte(testSpec))
	require.NoError(t, err)
	require.NoError(t, spec.Validate(context.Background()))

	e := echo.New()
	mw := Middleware(spec, nil, newTestAuthFunc(t, stub))

	reached := false
	handler := mw(func(c *echo.Context) error {
		reached = true
		return c.NoContent(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set(echo.HeaderAuthorization, authorization)
	}
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPath(path)

	if herr := handler(c); herr != nil {
		var he *echo.HTTPError
		if xerrors.As(herr, &he) {
			return he.Code, reached
		}
		return http.StatusInternalServerError, reached
	}
	return rec.Code, reached
}

// serveBodyWithoutLength は、上限 1MB の body limit の後ろにミドルウェアを置き、長さを知らせずに body を送る。
// 返り値は、エラーから決まるステータスとハンドラ到達の有無。
func serveBodyWithoutLength(t *testing.T, path, body string) (int, bool) {
	t.Helper()

	spec, err := openapi3.NewLoader().LoadFromData([]byte(bodyTestSpec))
	require.NoError(t, err)

	reached := false
	handler := bodylimit.Middleware(1)(Middleware(spec, nil, nil)(func(c *echo.Context) error {
		reached = true
		return c.NoContent(http.StatusOK)
	}))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, io.NopCloser(strings.NewReader(body)))
	require.Equal(t, int64(-1), req.ContentLength)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()

	if herr := handler(echo.New().NewContext(req, rec)); herr != nil {
		return echo.StatusCode(herr), reached
	}
	return rec.Code, reached
}

func TestMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Authnスロットが仕込まれている", func(t *testing.T) {
			t.Parallel()

			spec := &openapi3.T{}
			mw := Middleware(spec, nil, nil)

			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			e := echo.New()
			c := e.NewContext(req, rec)

			handler := mw(func(_ *echo.Context) error {
				return nil
			})

			_ = handler(c)

			// ミドルウェアが Authn スロットを仕込んでいることを確認（Set が成功し Get で読める）。
			a, err := authbd.New("u1", authbd.IssuerMock, nil, nil)
			require.NoError(t, err)
			require.True(t, ctxhelper.SetAuthn(c.Request().Context(), *a))

			got, ok := ctxhelper.GetAuthn(c.Request().Context())
			assert.True(t, ok)
			assert.Equal(t, a.Subject(), got.Subject())
		})

		t.Run("StreamGrantスロットが仕込まれている", func(t *testing.T) {
			t.Parallel()

			spec, err := openapi3.NewLoader().LoadFromData([]byte(testSpec))
			require.NoError(t, err)
			mw := Middleware(spec, nil, nil)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/public", nil)
			rec := httptest.NewRecorder()
			e := echo.New()
			c := e.NewContext(req, rec)

			grant := rt.StreamGrant{Subject: "s", Destination: "d"}
			reached := false
			handler := mw(func(c *echo.Context) error {
				// 後段が見る request の context にスロットがあり、仕込まれた直後は未設定で、書き込めること。
				reached = true
				_, err := ctxhelper.RequireStreamGrant(c.Request().Context())
				require.ErrorIs(t, err, ctxhelper.ErrStreamGrantMissing)
				assert.True(t, ctxhelper.SetStreamGrant(c.Request().Context(), grant))
				return nil
			})

			require.NoError(t, handler(c))
			require.True(t, reached)

			got, err := ctxhelper.RequireStreamGrant(c.Request().Context())
			require.NoError(t, err)
			assert.Equal(t, grant, got)
		})

		t.Run("完全公開のoperationは認証を要求しない", func(t *testing.T) {
			t.Parallel()

			status, reached := serveTestSpec(t, authnStub{}, "/public", "")
			assert.Equal(t, http.StatusOK, status)
			assert.True(t, reached)
		})

		t.Run("完全公開のoperationは無効なトークンを付けても素通りする", func(t *testing.T) {
			t.Parallel()

			stub := authnStub{authenticateErr: xerrors.Wrap(apperror.ErrUnauthenticated, "expired")}
			status, reached := serveTestSpec(t, stub, "/public", "Bearer broken")
			assert.Equal(t, http.StatusOK, status)
			assert.True(t, reached)
		})

		t.Run("完全保護のoperationは有効なトークンで到達する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveTestSpec(t, authnStub{}, "/protected", "Bearer valid")
			assert.Equal(t, http.StatusOK, status)
			assert.True(t, reached)
		})

		t.Run("任意認証のoperationはトークンが無ければゲストとして到達する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveTestSpec(t, authnStub{}, "/optional", "")
			assert.Equal(t, http.StatusOK, status)
			assert.True(t, reached)
		})

		t.Run("任意認証のoperationは有効なトークンで到達する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveTestSpec(t, authnStub{}, "/optional", "Bearer valid")
			assert.Equal(t, http.StatusOK, status)
			assert.True(t, reached)
		})

		t.Run("長さを知らせない本文も、上限内なら到達する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveBodyWithoutLength(t, "/messages", `{"text":"a"}`)
			assert.Equal(t, http.StatusOK, status)
			assert.True(t, reached)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長さを知らせない本文が上限を超えたら413で拒否する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveBodyWithoutLength(t, "/messages", `{"text":"`+strings.Repeat("a", 1_000_000)+`"}`)
			assert.Equal(t, http.StatusRequestEntityTooLarge, status)
			assert.False(t, reached)
		})

		t.Run("サインインでも、長さを知らせない本文が上限を超えたら413で拒否する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveBodyWithoutLength(t, "/v1/sign-ins", `{"text":"`+strings.Repeat("a", 1_000_000)+`"}`)
			assert.Equal(t, http.StatusRequestEntityTooLarge, status)
			assert.False(t, reached)
		})

		t.Run("ハンドラが返したエラーは、原因に413を含んでいてもそのまま返す", func(t *testing.T) {
			t.Parallel()

			spec, err := openapi3.NewLoader().LoadFromData([]byte(testSpec))
			require.NoError(t, err)
			want := echo.NewHTTPError(http.StatusBadGateway, "upstream").Wrap(echo.ErrStatusRequestEntityTooLarge)
			handler := Middleware(spec, nil, nil)(func(_ *echo.Context) error { return want })
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/public", nil)

			assert.Same(t, want, handler(echo.New().NewContext(req, httptest.NewRecorder())))
		})

		t.Run("上限内でも、スキーマに合わない本文は400で拒否する", func(t *testing.T) {
			t.Parallel()

			status, reached := serveBodyWithoutLength(t, "/messages", `{}`)
			assert.Equal(t, http.StatusBadRequest, status)
			assert.False(t, reached)
		})

		t.Run("完全保護のoperationは無効なトークンを401で拒否する", func(t *testing.T) {
			t.Parallel()

			stub := authnStub{authenticateErr: xerrors.Wrap(apperror.ErrUnauthenticated, "expired")}
			status, reached := serveTestSpec(t, stub, "/protected", "Bearer broken")
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.False(t, reached)
		})

		t.Run("任意認証のoperationは無効なトークンを401で拒否する", func(t *testing.T) {
			t.Parallel()

			stub := authnStub{authenticateErr: xerrors.Wrap(apperror.ErrUnauthenticated, "expired")}
			status, reached := serveTestSpec(t, stub, "/optional", "Bearer broken")
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.False(t, reached)
		})

		t.Run("任意認証のoperationはidentity解決の利用不能を503で返す", func(t *testing.T) {
			t.Parallel()

			stub := authnStub{resolveErr: xerrors.Wrap(apperror.ErrUnavailable, "database is down")}
			status, reached := serveTestSpec(t, stub, "/optional", "Bearer valid")
			assert.Equal(t, http.StatusServiceUnavailable, status)
			assert.False(t, reached)
		})

		t.Run("任意認証のoperationはidentity解決のその他の障害を500で返す", func(t *testing.T) {
			t.Parallel()

			stub := authnStub{resolveErr: xerrors.Wrap(apperror.ErrInternal, "unexpected")}
			status, reached := serveTestSpec(t, stub, "/optional", "Bearer valid")
			assert.Equal(t, http.StatusInternalServerError, status)
			assert.False(t, reached)
		})

		t.Run("任意認証のoperationはidentityが見つからない場合を401で拒否する", func(t *testing.T) {
			t.Parallel()

			stub := authnStub{resolveErr: xerrors.Wrap(apperror.ErrUnauthenticated, "identity not found")}
			status, reached := serveTestSpec(t, stub, "/optional", "Bearer valid")
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.False(t, reached)
		})
	})
}

func Test_restoreBodyLimitStatus(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文の上限による失敗は、原因を保った413にする", func(t *testing.T) {
			t.Parallel()

			cause := &openapi3filter.RequestError{Reason: "reading failed", Err: echo.ErrStatusRequestEntityTooLarge}
			original := &echo.HTTPError{Code: http.StatusBadRequest, Message: "reading failed"}
			var wrapped *echo.HTTPError
			require.ErrorAs(t, original.Wrap(cause), &wrapped)

			err := restoreBodyLimitStatus(nil, wrapped)

			assert.Equal(t, http.StatusRequestEntityTooLarge, echo.StatusCode(err))
			var got *openapi3filter.RequestError
			require.ErrorAs(t, err, &got)
			assert.Same(t, cause, got)
		})

		t.Run("認証が選んだステータスは、原因に413を含んでいても変えない", func(t *testing.T) {
			t.Parallel()

			var original *echo.HTTPError
			require.ErrorAs(t, echo.NewHTTPError(http.StatusServiceUnavailable, "").
				Wrap(echo.ErrStatusRequestEntityTooLarge), &original)

			assert.Same(t, original, restoreBodyLimitStatus(nil, original))
		})

		t.Run("ほかの失敗は、そのまま返す", func(t *testing.T) {
			t.Parallel()

			original := echo.NewHTTPError(http.StatusBadRequest, "schema violation")

			assert.Same(t, original, restoreBodyLimitStatus(nil, original))
		})
	})
}

func Test_failClosed(t *testing.T) {
	t.Parallel()

	newContext := func(t *testing.T, ctx context.Context) *echo.Context {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		return echo.New().NewContext(req, httptest.NewRecorder())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗が記録されていなければハンドラを呼ぶ", func(t *testing.T) {
			t.Parallel()

			called := false
			handler := failClosed(func(_ *echo.Context) error {
				called = true
				return nil
			})

			require.NoError(t, handler(newContext(t, ctxhelper.WithAuthn(context.Background()))))
			assert.True(t, called)
		})

		t.Run("スロット自体が無ければハンドラを呼ぶ", func(t *testing.T) {
			t.Parallel()

			called := false
			handler := failClosed(func(_ *echo.Context) error {
				called = true
				return nil
			})

			require.NoError(t, handler(newContext(t, context.Background())))
			assert.True(t, called)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗が記録されていればハンドラを呼ばずその失敗を返す", func(t *testing.T) {
			t.Parallel()

			want := xerrors.New("authentication failed")
			ctx := ctxhelper.WithAuthn(context.Background())
			require.True(t, ctxhelper.SetAuthnFailure(ctx, want))

			called := false
			handler := failClosed(func(_ *echo.Context) error {
				called = true
				return nil
			})

			require.ErrorIs(t, handler(newContext(t, ctx)), want)
			assert.False(t, called)
		})
	})
}

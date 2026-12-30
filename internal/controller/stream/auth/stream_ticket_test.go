package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/labstack/echo/v5"
	oapimw "github.com/oapi-codegen/echo-v5-middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	mock_realtime "go-boilerplate/internal/usecase/realtime/mock"
)

var apiKeyScheme = &openapi3.SecurityScheme{Type: "apiKey", In: "query", Name: "ticket"}

func newInput(t *testing.T, target string, scheme *openapi3.SecurityScheme, withSlot bool) *openapi3filter.AuthenticationInput {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if withSlot {
		req = req.WithContext(ctxhelper.WithStreamGrant(req.Context()))
	}
	return &openapi3filter.AuthenticationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: map[string]string{"destination": "stream-1"},
		},
		SecuritySchemeName: SchemeName,
		SecurityScheme:     scheme,
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したverifierで検証する認証器を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			v.EXPECT().Verify(gomock.Any(), "raw", rt.StreamID("stream-1")).Return(rt.StreamGrant{Subject: "s"}, nil)

			s := New(v)
			in := newInput(t, "/v1/streams/stream-1?ticket=raw", apiKeyScheme, true)
			require.NoError(t, s.Authenticate(context.Background(), in))
		})
	})
}

// TestStreamTicketSchemeDeclaration は、担当する scheme が openapi.yaml に query の apiKey として宣言されていることを固定する
// contract test です（production の対応物は無い）。
func TestStreamTicketSchemeDeclaration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("StreamTicketはspecにapiKey/queryとして宣言されている", func(t *testing.T) {
			t.Parallel()
			spec, err := validator.GetValidator()
			require.NoError(t, err)
			declared, ok := spec.Components.SecuritySchemes[SchemeName]
			require.True(t, ok, "openapi.yaml の securitySchemes に %s が無い", SchemeName)
			assert.Equal(t, "apiKey", declared.Value.Type)
			assert.Equal(t, "query", declared.Value.In)
		})
	})
}

func Test_streamTicket_Scheme(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("StreamTicketを返す", func(t *testing.T) {
			t.Parallel()
			s := &streamTicket{}
			assert.Equal(t, "StreamTicket", s.Scheme())
		})
	})
}

func Test_streamTicket_Authenticate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言されたパラメータの生値とpathのdestinationで検証しStreamGrantへ書く", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			want := rt.StreamGrant{Subject: "subject-1", Destination: "stream-1", Scope: "read", InitialCursor: 3}
			v.EXPECT().Verify(gomock.Any(), "raw-ticket", rt.StreamID("stream-1")).Return(want, nil)

			in := newInput(t, "/v1/streams/stream-1?ticket=raw-ticket&after=1", apiKeyScheme, true)
			require.NoError(t, New(v).Authenticate(context.Background(), in))

			got, err := ctxhelper.RequireStreamGrant(in.RequestValidationInput.Request.Context())
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})

		t.Run("検証にはバリデータの引数ではなくリクエストのcontextを渡す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			type ctxKey struct{}
			in := newInput(t, "/v1/streams/stream-1?ticket=raw-ticket", apiKeyScheme, true)
			req := in.RequestValidationInput.Request
			in.RequestValidationInput.Request = req.WithContext(context.WithValue(req.Context(), ctxKey{}, "request"))
			v.EXPECT().Verify(gomock.Any(), "raw-ticket", rt.StreamID("stream-1")).
				DoAndReturn(func(ctx context.Context, _ string, _ rt.StreamID) (rt.StreamGrant, error) {
					assert.Equal(t, "request", ctx.Value(ctxKey{}))
					return rt.StreamGrant{}, nil
				})

			require.NoError(t, New(v).Authenticate(context.WithValue(context.Background(), ctxKey{}, "validator"), in))
		})

		t.Run("同じ生値とdestinationで検証し直す手段をスロットへ置く", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			v.EXPECT().Verify(gomock.Any(), "raw-ticket", rt.StreamID("stream-1")).
				Return(rt.StreamGrant{Subject: "subject-1"}, nil).Times(2)

			in := newInput(t, "/v1/streams/stream-1?ticket=raw-ticket", apiKeyScheme, true)
			require.NoError(t, New(v).Authenticate(context.Background(), in))
			ctx := in.RequestValidationInput.Request.Context()

			revalidate, ok := ctxhelper.GetStreamRevalidator(ctx)

			require.True(t, ok, "再検証の手段が置かれること")
			require.NoError(t, revalidate(ctx), "生値を持ち出さずに同じ検証を繰り返せること")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検証に失敗すればそのエラーを返しStreamGrantは書かれない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			v.EXPECT().Verify(gomock.Any(), "", rt.StreamID("stream-1")).Return(rt.StreamGrant{}, ucrealtime.ErrTicketInvalid)

			in := newInput(t, "/v1/streams/stream-1", apiKeyScheme, true)
			err := New(v).Authenticate(context.Background(), in)

			require.ErrorIs(t, err, ucrealtime.ErrTicketInvalid)
			_, err = ctxhelper.RequireStreamGrant(in.RequestValidationInput.Request.Context())
			require.ErrorIs(t, err, ctxhelper.ErrStreamGrantMissing)
		})

		authenticateWithEcho := func(t *testing.T, cause error) *httptest.ResponseRecorder {
			t.Helper()

			v := mock_realtime.NewMockTicketVerifier(gomock.NewController(t))
			v.EXPECT().Verify(gomock.Any(), "raw", rt.StreamID("stream-1")).Return(rt.StreamGrant{}, cause)
			in := newInput(t, "/v1/streams/stream-1?ticket=raw", apiKeyScheme, true)
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(in.RequestValidationInput.Request, rec)
			//nolint:staticcheck // validator が echo.Context を渡すときの key をそのまま使う。
			ctx := context.WithValue(context.Background(), oapimw.EchoContextKey, c)

			require.ErrorIs(t, New(v).Authenticate(ctx, in), cause)

			return rec
		}

		t.Run("ticketを確かめられなければRetry-Afterを添える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "5", authenticateWithEcho(t, apperror.ErrUnavailable).Header().Get("Retry-After"))
		})

		t.Run("無効なticketにはRetry-Afterを添えない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, authenticateWithEcho(t, ucrealtime.ErrTicketInvalid).Header().Get("Retry-After"))
		})

		t.Run("echo.Contextが無くても、ticketを確かめられないエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()
			v := mock_realtime.NewMockTicketVerifier(gomock.NewController(t))
			v.EXPECT().Verify(gomock.Any(), "raw", rt.StreamID("stream-1")).
				Return(rt.StreamGrant{}, apperror.ErrUnavailable)

			err := New(v).Authenticate(
				context.Background(), newInput(t, "/v1/streams/stream-1?ticket=raw", apiKeyScheme, true),
			)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("schemeにパラメータ名が無ければ検証せずErrSchemeDeclarationMissing", func(t *testing.T) {
			t.Parallel()
			v := mock_realtime.NewMockTicketVerifier(gomock.NewController(t))
			unnamed := &openapi3.SecurityScheme{Type: "apiKey", In: "query"}

			err := New(v).Authenticate(context.Background(), newInput(t, "/v1/streams/stream-1?ticket=raw", unnamed, true))

			require.ErrorIs(t, err, ErrSchemeDeclarationMissing)
		})

		t.Run("schemeの宣言が渡されなければ検証せずErrSchemeDeclarationMissing", func(t *testing.T) {
			t.Parallel()
			v := mock_realtime.NewMockTicketVerifier(gomock.NewController(t))

			err := New(v).Authenticate(context.Background(), newInput(t, "/v1/streams/stream-1?ticket=raw", nil, true))

			require.ErrorIs(t, err, ErrSchemeDeclarationMissing)
		})

		t.Run("StreamGrantスロットが無ければErrStreamGrantSlotNotFound", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			v.EXPECT().Verify(gomock.Any(), "raw", rt.StreamID("stream-1")).Return(rt.StreamGrant{}, nil)

			err := New(v).Authenticate(context.Background(), newInput(t, "/v1/streams/stream-1?ticket=raw", apiKeyScheme, false))

			require.ErrorIs(t, err, ErrStreamGrantSlotNotFound)
		})
	})
}

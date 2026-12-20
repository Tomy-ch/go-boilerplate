package signin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	challengesgen "go-boilerplate/internal/controller/handler/v1/sign-ins/challenges/gen"
	"go-boilerplate/internal/controller/handler/v1/sign-ins/gen"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	"go-boilerplate/internal/observability"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBindHandler(t *testing.T) {
	t.Parallel()

	e := echo.New()
	BindHandler(e, observability.NewNoopTracerFactory(t), nil)
	registered := make(map[string]string)
	for _, route := range e.Router().Routes() {
		registered[route.Path] = route.Method
	}
	assert.Equal(t, map[string]string{
		"/v1/sign-ins": http.MethodPost,
	}, registered)
}

func Test_server_PostSignIns(t *testing.T) {
	t.Parallel()

	handler := &server{tracer: observability.NewMockControllerLayerTracer(t)}
	res, err := handler.PostSignIns(t.Context(), gen.PostSignInsRequestObject{})
	require.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.Nil(t, res)
}

func TestSignInResponseContract(t *testing.T) {
	t.Parallel()

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	start := spec.Paths.Find("/v1/sign-ins").Post.Responses.Status(http.StatusOK).Value
	challenge := spec.Paths.Find("/v1/sign-ins/challenges").Post.Responses.Status(http.StatusOK).Value
	startSchema := start.Content["application/json"].Schema.Value
	challengeSchema := challenge.Content["application/json"].Schema.Value
	deadline := time.Date(2030, time.January, 1, 0, 3, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認証完了を生成型で書き出せる", func(t *testing.T) {
			t.Parallel()

			var body gen.SignInResponse
			require.NoError(t, body.FromSignInAuthenticated(gen.SignInAuthenticated{
				Status: gen.Authenticated, AccessToken: "synthetic-only", ExpiresAt: deadline,
				Issuer: "https://issuer.example", Subject: "subject-example",
			}))
			res := gen.PostSignIns200JSONResponse{
				Body: body, Headers: gen.PostSignIns200ResponseHeaders{CacheControl: "no-store"},
			}
			w := httptest.NewRecorder()
			require.NoError(t, res.VisitPostSignInsResponse(w))
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded))
			require.NoError(t, startSchema.VisitJSON(decoded))
			require.NoError(t, challengeSchema.VisitJSON(decoded))
		})

		t.Run("同種の追加入力を継続応答で表現できる", func(t *testing.T) {
			t.Parallel()

			var body challengesgen.SignInResponse
			require.NoError(t, body.FromSignInChallenge(challengesgen.SignInChallenge{
				Status: challengesgen.Challenge, Challenge: challengesgen.SignInChallengeChallengeTotp,
				Continuation: "handle-example-0002", ExpiresAt: deadline,
			}))
			res := challengesgen.PostSignInChallenges200JSONResponse{
				Body: body, Headers: challengesgen.PostSignInChallenges200ResponseHeaders{CacheControl: "no-store"},
			}
			w := httptest.NewRecorder()
			require.NoError(t, res.VisitPostSignInChallengesResponse(w))
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded))
			require.NoError(t, challengeSchema.VisitJSON(decoded))
			require.NoError(t, startSchema.VisitJSON(decoded))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完了と継続が混在する応答を拒否する", func(t *testing.T) {
			t.Parallel()

			require.Error(t, startSchema.VisitJSON(map[string]any{
				"status": "authenticated", "accessToken": "synthetic-only", "expiresAt": deadline.Format(time.RFC3339),
				"issuer": "https://issuer.example", "subject": "subject-example", "continuation": "handle-example-0002",
			}))
		})
		t.Run("未知の追加入力の種類を拒否する", func(t *testing.T) {
			t.Parallel()

			require.Error(t, challengeSchema.VisitJSON(map[string]any{
				"status": "challenge", "challenge": "unknown", "continuation": "handle-example-0001",
				"expiresAt": deadline.Format(time.RFC3339),
			}))
		})
		t.Run("空の応答を拒否する", func(t *testing.T) {
			t.Parallel()

			require.Error(t, challengeSchema.VisitJSON(nil))
		})
	})
}

package integration

import (
	"context"
	_ "embed"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/handler/health"
	signin "go-boilerplate/internal/controller/handler/v1/sign-ins"
	"go-boilerplate/internal/controller/httpstack/oapi"
	"go-boilerplate/internal/controller/httpstack/oapi/auth"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/di/server/extension/instrumentation"
	"go-boilerplate/internal/di/server/extension/outbound"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	signinboundary "go-boilerplate/internal/usecase/boundary/signin"
	signinusecase "go-boilerplate/internal/usecase/signin"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	outerTraceID   = "0102030405060708090a0b0c0d0e0f10"
	outerSampled   = "00-" + outerTraceID + "-0102030405060708-01"
	outerUnsampled = "00-" + outerTraceID + "-0102030405060708-00"
)

var (
	//go:embed testdata/o11y/health.golden
	healthSpansGolden string
	//go:embed testdata/o11y/signin_success.golden
	signInSuccessSpansGolden string
	//go:embed testdata/o11y/signin_invalid.golden
	signInInvalidSpansGolden string
	//go:embed testdata/o11y/signin_error.golden
	signInErrorSpansGolden string
	//go:embed testdata/o11y/signin_panic.golden
	signInPanicSpansGolden string

	// ephemeralPort は、起動のたびに変わる待受ポートと接続元ポートの属性です。
	ephemeralPort = regexp.MustCompile(`((?:server|network\.peer)\.port)=INT64:"[1-9][0-9]*"`)
)

// startUsecase は、サインイン開始だけを関数で差し替えたユースケースです。
type startUsecase struct {
	signinusecase.Usecase

	start func(ctx context.Context) (signinusecase.Result, error)
}

// Start は、差し替えた関数へ ctx を渡します。
func (u startUsecase) Start(ctx context.Context, _ signinusecase.StartParams) (signinusecase.Result, error) {
	return u.start(ctx)
}

// tracedEcho は、本番のトレースと panic 復帰のミドルウェアを配線した Echo と、その span の記録器を返します。
// トレースのミドルウェアは OTel の global から provider を取るため、呼び出し元は直列に走る必要があります。
func tracedEcho(t *testing.T) (*echo.Echo, *testkit.SpanRecorder) {
	t.Helper()

	rec := testkit.NewSpanRecorder(t)
	rec.InstallGlobal(t, observability.NewTextMapPropagator())

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	cfg := config.MockConfigForTest(t)
	logger := logging.NewTestLogger(t)

	e := echo.New()
	UseAppErrorHandlerWithLogger(t, e, logger,
		instrumentation.ObservabilityMiddleware(config.NewObservabilityConfig(cfg)).Middleware,
		outbound.RecoveryMiddleware(logger, logging.NewTestLogFieldBuilder(t),
			config.NewApplicationConfig(cfg), redaction.FromSpec(spec)).Middleware,
	)

	return e, rec
}

// tracedSignIns は、service を呼ぶサインイン開始のサーバーと、その span の記録器を返します。
func tracedSignIns(
	t *testing.T, start func(ctx context.Context) (signinusecase.Result, error),
) (*Server, *testkit.SpanRecorder) {
	t.Helper()

	e, rec := tracedEcho(t)
	spec, err := validator.GetValidator()
	require.NoError(t, err)
	ctrl := gomock.NewController(t)
	authenticate, err := auth.NewAuthenticator(
		authmock.NewMockAuthenticator(ctrl), authmock.NewMockIdentityResolver(ctrl),
		[]auth.SchemeAuthenticator{mockBFF(t, 1)},
	)
	require.NoError(t, err)
	e.Use(oapi.Middleware(spec, nil, authenticate))
	signin.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()), startUsecase{start: start})

	return StartServer(t, e), rec
}

// postSignIn は、traceparent と Baggage を添えてサインイン開始を呼びます。
func postSignIn(srv *Server, body, traceparent string) *http.Response {
	headers := http.Header{serviceHeader: {serviceFixture}}
	headers.Set("Baggage", "tenant=example")
	if traceparent != "" {
		headers.Set("Traceparent", traceparent)
	}

	return srv.Do(http.MethodPost, signInsPath, strings.NewReader(body), echo.MIMEApplicationJSON, headers)
}

// renderBoundary は、起動のたびに変わるポートだけを伏せて rec を描画します。
func renderBoundary(rec *testkit.SpanRecorder) string {
	return ephemeralPort.ReplaceAllString(rec.Render(), `$1=INT64:"<port>"`)
}

// expandSizes は、期待値の <request> と <response> を本文の長さへ展開します。
func expandSizes(golden, request, response string) string {
	return strings.NewReplacer(
		"<request>", strconv.Itoa(len(request)), "<response>", strconv.Itoa(len(response)),
	).Replace(golden)
}

// responseText は、応答の本文を文字列で返します。
func responseText(t *testing.T, res *http.Response) string {
	t.Helper()

	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)

	return string(raw)
}

// TestHealthSpans は、OTel の global を差し替えるため直列に実行します。
func TestHealthSpans(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER", "always_on")

	t.Run("正常系", func(t *testing.T) {
		t.Run("要求ごとに別のtraceでHTTPのspanの下にControllerのspanを作る", func(t *testing.T) {
			e, rec := tracedEcho(t)
			health.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()))
			srv := StartServer(t, e)

			first := srv.Do(http.MethodGet, "/health", nil, "", nil)
			second := srv.Do(http.MethodGet, "/health", nil, "", nil)

			require.Equal(t, http.StatusOK, first.StatusCode)
			require.Equal(t, http.StatusOK, second.StatusCode)
			assert.Equal(t, expandSizes(healthSpansGolden, "", responseText(t, first)), renderBoundary(rec))
		})
	})
}

// TestSignInSpans は、OTel の global を差し替えるため直列に実行します。
func TestSignInSpans(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER", "always_on")

	authenticated := signinusecase.Result{Token: &signinboundary.Token{
		Value: "synthetic-api-token", Issuer: "example", Subject: "subject",
		ExpiresAt: time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC),
	}}

	t.Run("正常系", func(t *testing.T) {
		t.Run("外の親を継いだControllerのspanとBaggageをusecaseへ渡す", func(t *testing.T) {
			var got context.Context
			srv, rec := tracedSignIns(t, func(ctx context.Context) (signinusecase.Result, error) {
				got = ctx
				assert.Equal(t, testkit.SpanState{Valid: true, Recording: true}, testkit.SpanStateOf(ctx))

				return authenticated, nil
			})

			res := postSignIn(srv, startFixture, outerSampled)

			require.Equal(t, http.StatusOK, res.StatusCode)
			assert.Equal(t, expandSizes(signInSuccessSpansGolden, startFixture, responseText(t, res)), renderBoundary(rec))
			traceID, spanID := testkit.SpanIDsOf(got)
			assert.Equal(t, outerTraceID, traceID)
			assert.Equal(t, "1.1", rec.Relabel(spanID))
			assert.Equal(t, "tenant=example", testkit.BaggageOf(got))
		})

		t.Run("採取しない外の親ならspanを記録せずtraceだけを継ぐ", func(t *testing.T) {
			var got context.Context
			srv, rec := tracedSignIns(t, func(ctx context.Context) (signinusecase.Result, error) {
				got = ctx

				return authenticated, nil
			})

			res := postSignIn(srv, startFixture, outerUnsampled)

			require.Equal(t, http.StatusOK, res.StatusCode)
			assert.Empty(t, rec.Render())
			assert.Equal(t, testkit.SpanState{Valid: true}, testkit.SpanStateOf(got))
			traceID, _ := testkit.SpanIDsOf(got)
			assert.Equal(t, outerTraceID, traceID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("入力の検証に失敗すればControllerのspanを作らない", func(t *testing.T) {
			const invalid = `{"attemptId":"attempt-example-0001"}`
			srv, rec := tracedSignIns(t, func(context.Context) (signinusecase.Result, error) {
				assert.Fail(t, "検証に失敗した要求が usecase へ届いている")

				return signinusecase.Result{}, nil
			})

			res := postSignIn(srv, invalid, "")

			require.Equal(t, http.StatusBadRequest, res.StatusCode)
			assert.Equal(t, expandSizes(signInInvalidSpansGolden, invalid, ""), renderBoundary(rec))
		})

		t.Run("usecaseのエラーをHTTPのspanにだけ記録する", func(t *testing.T) {
			srv, rec := tracedSignIns(t, func(context.Context) (signinusecase.Result, error) {
				return signinusecase.Result{}, apperror.ErrUnavailable
			})

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
			assert.Equal(t, expandSizes(signInErrorSpansGolden, startFixture, ""), renderBoundary(rec))
		})

		t.Run("panicしても両方のspanを終了する", func(t *testing.T) {
			srv, rec := tracedSignIns(t, func(context.Context) (signinusecase.Result, error) {
				panic(apperror.ErrInternal)
			})

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusInternalServerError, res.StatusCode)
			assert.Equal(t, expandSizes(signInPanicSpansGolden, startFixture, ""), renderBoundary(rec))
		})
	})
}

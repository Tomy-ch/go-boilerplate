package integration

import (
	"context"
	"crypto/rand"
	_ "embed"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/handler/health"
	signin "go-boilerplate/internal/controller/handler/v1/sign-ins"
	"go-boilerplate/internal/controller/httpstack/oapi/auth"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/di/server/extension"
	"go-boilerplate/internal/di/server/extension/inbound"
	"go-boilerplate/internal/di/server/extension/instrumentation"
	"go-boilerplate/internal/di/server/extension/outbound"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencymock "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	signinboundary "go-boilerplate/internal/usecase/boundary/signin"
	providermock "go-boilerplate/internal/usecase/boundary/signin/mock"
	txmock "go-boilerplate/internal/usecase/boundary/tx/mock"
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

	peerPort = regexp.MustCompile(`(network\.peer\.port)=INT64:"[1-9][0-9]*"`)
)

type failingBinder struct{}

func (failingBinder) Bind(*echo.Context, any) error {
	return echo.NewHTTPError(http.StatusBadRequest, "synthetic bind failure")
}

// tracedEcho を使うテストは直列に実行します。トレースのミドルウェアが OTel の global から provider を取るためです。
func tracedEcho(t *testing.T, extra ...extension.UseMiddleware) (*echo.Echo, *testkit.SpanRecorder) {
	t.Helper()

	rec := testkit.NewSpanRecorder(t)
	rec.InstallGlobal(t, observability.NewTextMapPropagator())

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	cfg := config.MockConfigForTest(t)
	logger := logging.NewTestLogger(t)

	e := echo.New()
	UseAppErrorHandlerWithLogger(t, e, logger, append(extra,
		instrumentation.ObservabilityMiddleware(config.NewObservabilityConfig(cfg)).Middleware,
		outbound.RecoveryMiddleware(logger, logging.NewTestLogFieldBuilder(t),
			config.NewApplicationConfig(cfg), redaction.FromSpec(spec)).Middleware,
	)...)

	return e, rec
}

func tracedSignIns(
	t *testing.T, provider signinboundary.Provider, configure ...func(*echo.Echo),
) (*Server, *testkit.SpanRecorder) {
	t.Helper()

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	ctrl := gomock.NewController(t)
	authenticate, err := auth.NewAuthenticator(
		authmock.NewMockAuthenticator(ctrl), authmock.NewMockIdentityResolver(ctrl),
		[]auth.SchemeAuthenticator{mockBFF(t, 1)},
	)
	require.NoError(t, err)
	e, rec := tracedEcho(t, inbound.OpenAPIMiddleware(spec, nil, authenticate).Middleware)
	for _, apply := range configure {
		apply(e)
	}

	store := idempotencymock.NewMockStore(ctrl)
	store.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()
	manager := txmock.NewMockManager(ctrl)
	manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	).AnyTimes()
	signin.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()), signinusecase.New(
		provider, clocktest.NewMockClock(t, time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)),
		manager, store, rand.Text,
	))

	return StartServer(t, e), rec
}

func postSignIn(srv *Server, body, traceparent string) *http.Response {
	headers := http.Header{serviceHeader: {serviceFixture}}
	headers.Set("Baggage", "tenant=example")
	if traceparent != "" {
		headers.Set("Traceparent", traceparent)
	}

	return srv.Do(http.MethodPost, signInsPath, strings.NewReader(body), echo.MIMEApplicationJSON, headers)
}

// renderBoundary は、srv の待受ポートと接続元のポートを取り違えていないことを確かめ、両方を伏せて rec を描画します。
func renderBoundary(t *testing.T, srv *Server, rec *testkit.SpanRecorder) string {
	t.Helper()

	parsed, err := url.Parse(srv.baseURL)
	require.NoError(t, err)
	listening := `port=INT64:"` + parsed.Port() + `"`
	spans := rec.Render()
	assert.NotContains(t, spans, "network.peer."+listening)
	spans = strings.ReplaceAll(spans, "server."+listening, `server.port=INT64:"<port>"`)

	return peerPort.ReplaceAllString(spans, `$1=INT64:"<port>"`)
}

func expandSizes(golden, request, response string) string {
	return strings.NewReplacer(
		"<request>", strconv.Itoa(len(request)), "<response>", strconv.Itoa(len(response)),
	).Replace(golden)
}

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
			assert.Equal(t, expandSizes(healthSpansGolden, "", responseText(t, first)), renderBoundary(t, srv, rec))
		})
	})
}

// TestSignInSpans は、OTel の global を差し替えるため直列に実行します。
func TestSignInSpans(t *testing.T) {
	t.Setenv("OTEL_TRACES_SAMPLER", "always_on")

	authenticated := signinboundary.Step{Token: &signinboundary.Token{
		Value: "synthetic-api-token", Issuer: "example", Subject: "subject",
		ExpiresAt: time.Date(2030, time.January, 1, 1, 0, 0, 0, time.UTC),
	}}
	providerOf := func(
		t *testing.T, calls int, start func(context.Context, signinboundary.Credentials) (signinboundary.Step, error),
	) signinboundary.Provider {
		t.Helper()

		provider := providermock.NewMockProvider(gomock.NewController(t))
		provider.EXPECT().Start(gomock.Any(), gomock.Any()).DoAndReturn(start).Times(calls)

		return provider
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("外の親を継いだControllerのspanとBaggageをusecaseへ渡す", func(t *testing.T) {
			received := make(chan context.Context, 1)
			srv, rec := tracedSignIns(t, providerOf(t, 1,
				func(ctx context.Context, _ signinboundary.Credentials) (signinboundary.Step, error) {
					received <- ctx
					assert.Equal(t, testkit.SpanState{Valid: true, Recording: true}, testkit.SpanStateOf(ctx))

					return authenticated, nil
				}))

			res := postSignIn(srv, startFixture, outerSampled)

			require.Equal(t, http.StatusOK, res.StatusCode)
			assert.Equal(t, expandSizes(signInSuccessSpansGolden, startFixture, responseText(t, res)), renderBoundary(t, srv, rec))
			require.Len(t, received, 1)
			got := <-received
			traceID, spanID := testkit.SpanIDsOf(got)
			assert.Equal(t, outerTraceID, traceID)
			assert.Equal(t, "1.1", rec.Relabel(spanID))
			assert.Equal(t, "tenant=example", testkit.BaggageOf(got))
		})

		t.Run("採取しない外の親ならspanを記録せずtraceだけを継ぐ", func(t *testing.T) {
			received := make(chan context.Context, 1)
			srv, rec := tracedSignIns(t, providerOf(t, 1,
				func(ctx context.Context, _ signinboundary.Credentials) (signinboundary.Step, error) {
					received <- ctx

					return authenticated, nil
				}))

			res := postSignIn(srv, startFixture, outerUnsampled)

			require.Equal(t, http.StatusOK, res.StatusCode)
			assert.Empty(t, rec.Render())
			require.Len(t, received, 1)
			got := <-received
			assert.Equal(t, testkit.SpanState{Valid: true}, testkit.SpanStateOf(got))
			traceID, _ := testkit.SpanIDsOf(got)
			assert.Equal(t, outerTraceID, traceID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("入力の検証に失敗すればControllerのspanを作らない", func(t *testing.T) {
			const invalid = `{"attemptId":"attempt-example-0001"}`
			srv, rec := tracedSignIns(t, providerOf(t, 0, nil))

			res := postSignIn(srv, invalid, "")

			require.Equal(t, http.StatusBadRequest, res.StatusCode)
			assert.Equal(t, expandSizes(signInInvalidSpansGolden, invalid, ""), renderBoundary(t, srv, rec))
		})

		t.Run("検証を通った本文のバインドに失敗してもControllerのspanを作らない", func(t *testing.T) {
			srv, rec := tracedSignIns(t, providerOf(t, 0, nil), func(e *echo.Echo) { e.Binder = failingBinder{} })

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusBadRequest, res.StatusCode)
			assert.Equal(t, expandSizes(signInInvalidSpansGolden, startFixture, ""), renderBoundary(t, srv, rec))
		})

		t.Run("usecaseのエラーをHTTPのspanにだけ記録する", func(t *testing.T) {
			srv, rec := tracedSignIns(t, providerOf(t, 1,
				func(context.Context, signinboundary.Credentials) (signinboundary.Step, error) {
					return signinboundary.Step{}, apperror.ErrUnavailable
				}))

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
			assert.Equal(t, expandSizes(signInErrorSpansGolden, startFixture, ""), renderBoundary(t, srv, rec))
		})

		t.Run("panicしても両方のspanを終了する", func(t *testing.T) {
			srv, rec := tracedSignIns(t, providerOf(t, 1,
				func(context.Context, signinboundary.Credentials) (signinboundary.Step, error) {
					panic(apperror.ErrInternal)
				}))

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusInternalServerError, res.StatusCode)
			assert.Equal(t, expandSizes(signInPanicSpansGolden, startFixture, ""), renderBoundary(t, srv, rec))
		})
	})
}

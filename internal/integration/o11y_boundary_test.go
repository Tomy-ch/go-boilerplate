package integration

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/handler/health"
	signin "go-boilerplate/internal/controller/handler/v1/sign-ins"
	"go-boilerplate/internal/controller/httpstack/errorhandler"
	"go-boilerplate/internal/controller/httpstack/oapi/auth"
	"go-boilerplate/internal/controller/httpstack/oapi/validator"
	"go-boilerplate/internal/controller/httpstack/redaction"
	"go-boilerplate/internal/controller/httpstack/redmetrics"
	mock_redmetrics "go-boilerplate/internal/controller/httpstack/redmetrics/mock"
	"go-boilerplate/internal/di/server/extension"
	"go-boilerplate/internal/di/server/extension/inbound"
	"go-boilerplate/internal/di/server/extension/instrumentation"
	"go-boilerplate/internal/di/server/extension/outbound"
	"go-boilerplate/internal/di/server/extension/security"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	signinboundary "go-boilerplate/internal/usecase/boundary/signin"
	signinusecase "go-boilerplate/internal/usecase/signin"
	mock_signin "go-boilerplate/internal/usecase/signin/mock"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	tracesSamplerEnv = "OTEL_TRACES_SAMPLER"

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

	peerPort       = regexp.MustCompile(`(network\.peer\.port)=INT64:"[1-9][0-9]*"`)
	controllerSpan = regexp.MustCompile(`(?m)^\S+ "controller\..*\n(?: .*\n)*`)
)

type failingBinder struct{}

type exposeDetails struct{}

type brokenWriter struct {
	*httptest.ResponseRecorder

	onHeader func()
	statuses []int
	writes   int
}

func (failingBinder) Bind(*echo.Context, any) error {
	return echo.NewHTTPError(http.StatusBadRequest, "synthetic bind failure")
}

func (exposeDetails) Allows(*http.Request) bool { return true }

func (w *brokenWriter) WriteHeader(status int) {
	w.onHeader()
	w.statuses = append(w.statuses, status)
	w.ResponseRecorder.WriteHeader(status)
}

func (w *brokenWriter) Write([]byte) (int, error) {
	w.writes++

	return 0, io.ErrClosedPipe
}

// tracedEcho を使うテストは直列に実行します。トレースのミドルウェアが OTel の global から provider を取るためです。
func tracedEcho(t *testing.T) (*echo.Echo, *testkit.SpanRecorder) {
	t.Helper()

	return tracedEchoWithLogger(t, logging.NewTestLogger(t))
}

func tracedEchoWithLogger(
	t *testing.T, logger logging.Logger, extra ...extension.UseMiddleware,
) (*echo.Echo, *testkit.SpanRecorder) {
	t.Helper()

	rec := testkit.NewSpanRecorder(t)
	rec.InstallGlobal(t, observability.NewTextMapPropagator())

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	cfg := config.MockConfigForTest(t)

	e := echo.New()
	UseAppErrorHandlerWithLogger(t, e, logger, append(extra,
		instrumentation.ObservabilityMiddleware(config.NewObservabilityConfig(cfg)).Middleware,
		outbound.RecoveryMiddleware(logger, logging.NewTestLogFieldBuilder(t),
			config.NewApplicationConfig(cfg), redaction.FromSpec(spec)).Middleware,
	)...)

	return e, rec
}

func tracedSignIns(
	t *testing.T, uc signinusecase.Usecase, configure ...func(*echo.Echo),
) (*Server, *testkit.SpanRecorder) {
	t.Helper()

	return tracedSignInsWithLogger(t, logging.NewTestLogger(t), uc, configure...)
}

func tracedSignInsWithLogger(
	t *testing.T, logger logging.Logger, uc signinusecase.Usecase, configure ...func(*echo.Echo),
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
	e, rec := tracedEchoWithLogger(t, logger, inbound.OpenAPIMiddleware(spec, nil, authenticate).Middleware)
	for _, apply := range configure {
		apply(e)
	}

	signin.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()), uc)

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

// controllerSpans は、Controller の span の描画を、属性・event・link の行も含めて 1 件ずつ返します。
func controllerSpans(rec *testkit.SpanRecorder) []string {
	return controllerSpan.FindAllString(rec.Render(), -1)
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
	t.Run("正常系", func(t *testing.T) {
		t.Run("要求ごとに別のtraceでHTTPのspanの下にControllerのspanを作る", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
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

	t.Run("異常系", func(t *testing.T) {
		t.Run("応答の書き出しに失敗してもControllerのspanは書き出しの前に1つ終わっている", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			const finished = `1.1 "controller.health.GetHealth" kind=internal status=Unset:"" ` +
				`scope="controller.health" trace=T1 parent=1` + "\n"
			e, rec := tracedEcho(t)
			health.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()))
			var atHeader []string
			res := &brokenWriter{ResponseRecorder: httptest.NewRecorder(), onHeader: func() {
				atHeader = append(atHeader, controllerSpans(rec)...)
			}}

			e.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil))

			assert.Equal(t, []string{finished}, atHeader)
			assert.Equal(t, []string{finished}, controllerSpans(rec))
			assert.Equal(t, []int{http.StatusOK}, res.statuses)
			assert.Equal(t, 1, res.writes)
		})
	})
}

// TestSignInSpans は、OTel の global を差し替えるため直列に実行します。
func TestSignInSpans(t *testing.T) {
	authenticated := signinusecase.Result{Token: &signinboundary.Token{
		Value: "synthetic-api-token", Issuer: "example", Subject: "subject",
		ExpiresAt: time.Date(2030, time.January, 1, 1, 0, 0, 0, time.UTC),
	}}
	usecaseOf := func(
		t *testing.T, calls int, start func(context.Context, signinusecase.StartParams) (signinusecase.Result, error),
	) signinusecase.Usecase {
		t.Helper()

		uc := mock_signin.NewMockUsecase(gomock.NewController(t))
		uc.EXPECT().Start(gomock.Any(), gomock.Any()).DoAndReturn(start).Times(calls)

		return uc
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("外の親を継いだControllerのspanとBaggageをusecaseへ渡す", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			received := make(chan context.Context, 1)
			srv, rec := tracedSignIns(t, usecaseOf(t, 1,
				func(ctx context.Context, _ signinusecase.StartParams) (signinusecase.Result, error) {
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
			t.Setenv(tracesSamplerEnv, "always_on")
			received := make(chan context.Context, 1)
			srv, rec := tracedSignIns(t, usecaseOf(t, 1,
				func(ctx context.Context, _ signinusecase.StartParams) (signinusecase.Result, error) {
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
			t.Setenv(tracesSamplerEnv, "always_on")
			const invalid = `{"attemptId":"attempt-example-0001"}`
			srv, rec := tracedSignIns(t, usecaseOf(t, 0, nil))

			res := postSignIn(srv, invalid, "")

			require.Equal(t, http.StatusBadRequest, res.StatusCode)
			assert.Equal(t, expandSizes(signInInvalidSpansGolden, invalid, ""), renderBoundary(t, srv, rec))
		})

		t.Run("検証を通った本文のバインドに失敗してもControllerのspanを作らない", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			srv, rec := tracedSignIns(t, usecaseOf(t, 0, nil), func(e *echo.Echo) { e.Binder = failingBinder{} })

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusBadRequest, res.StatusCode)
			assert.Equal(t, expandSizes(signInInvalidSpansGolden, startFixture, ""), renderBoundary(t, srv, rec))
		})

		t.Run("usecaseのエラーをHTTPのspanにだけ記録する", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			srv, rec := tracedSignIns(t, usecaseOf(t, 1,
				func(context.Context, signinusecase.StartParams) (signinusecase.Result, error) {
					return signinusecase.Result{}, apperror.ErrUnavailable
				}))

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
			assert.Equal(t, expandSizes(signInErrorSpansGolden, startFixture, ""), renderBoundary(t, srv, rec))
		})

		t.Run("panicしても両方のspanを終了する", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			srv, rec := tracedSignIns(t, usecaseOf(t, 1,
				func(context.Context, signinusecase.StartParams) (signinusecase.Result, error) {
					panic(apperror.ErrInternal)
				}))

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusInternalServerError, res.StatusCode)
			assert.Equal(t, expandSizes(signInPanicSpansGolden, startFixture, ""), renderBoundary(t, srv, rec))
		})

		t.Run("panicの復旧のログはHTTPのspanを指し1件だけ出る", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			extract := observability.NewTraceExtractor(config.NewObservabilityConfig(config.MockConfigForTest(t)))
			logger, written := logging.NewJSONTestLogger(t, logging.LevelInfo(), logging.LevelError(), extract,
				time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
			srv, rec := tracedSignInsWithLogger(t, logger, usecaseOf(t, 1,
				func(context.Context, signinusecase.StartParams) (signinusecase.Result, error) {
					panic(apperror.ErrInternal)
				}))

			res := postSignIn(srv, startFixture, "")

			require.Equal(t, http.StatusInternalServerError, res.StatusCode)
			srv.ts.Close()
			lines := slices.Collect(strings.Lines(written()))
			require.Len(t, lines, 1)
			var logged map[string]any
			require.NoError(t, json.Unmarshal([]byte(lines[0]), &logged))
			assert.Equal(t, "panic recovered", logged["msg"])
			assert.Equal(t, "T1", rec.Relabel(fmt.Sprint(logged[logging.TraceIDKey])))
			assert.Equal(t, "1", rec.Relabel(fmt.Sprint(logged[logging.SpanIDKey])))
		})
	})
}

// TestErrorResponseStatus は、OTel の global を差し替えるため直列に実行します。
func TestErrorResponseStatus(t *testing.T) {
	const path = "/example"
	recorded := regexp.MustCompile(
		`(?m)^\S+ (http\.server\.\S+) .*\n  \{.*http\.response\.status_code=INT64:"(\d+)".*\} count=1 `,
	)
	serve := func(t *testing.T, failure error, status int, statusClass string) (*http.Response, string, string) {
		t.Helper()

		spans, metrics := testkit.NewSpanRecorder(t), testkit.NewMetricRecorder(t)
		spans.InstallGlobal(t, observability.NewTextMapPropagator())
		metrics.InstallGlobal(t)
		red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
		red.EXPECT().Observe(http.MethodPost, path, status, statusClass, gomock.Any())
		spec, err := validator.GetValidator()
		require.NoError(t, err)
		cfg := config.MockConfigForTest(t)
		obsCfg, lf := config.NewObservabilityConfig(cfg), logging.NewTestLogFieldBuilder(t)
		logger, logs := logging.NewObservedTestLogger(t)

		e := echo.New()
		require.NoError(t, extension.ApplyPreMiddlewares(e, logger, []extension.PreMiddleware{
			inbound.TimeoutPreMiddleware(config.NewServerConfig(cfg)).Middleware,
		}))
		UseAppErrorHandlerWithLogger(t, e, logger,
			instrumentation.LoggingMiddleware(logger, lf, redaction.FromSpec(spec)).Middleware,
			instrumentation.HTTPRedMetricsMiddleware(red).Middleware,
			instrumentation.ObservabilityMiddleware(obsCfg).Middleware,
		)
		errorhandler.New(e, errorhandler.NewPolicies(exposeDetails{}, nil, redaction.FromSpec(spec)), logger, lf, obsCfg)
		e.POST(path, func(*echo.Context) error { return failure })
		srv := StartServer(t, e)

		res := srv.Do(http.MethodPost, path, http.NoBody, echo.MIMEApplicationJSON, nil)

		handled := logs.FilterMessage("request handled").All()
		require.Len(t, handled, 1)
		assert.EqualValues(t, status, handled[0].ContextMap()[logging.StatusKey])
		code := strconv.Itoa(status)
		measured := metrics.Render(t, "http.server.request.duration")
		assert.Equal(t, 3, strings.Count(measured, "\n  {"))
		points := map[string]string{}
		for _, m := range recorded.FindAllStringSubmatch(measured, -1) {
			points[m[1]] = m[2]
		}
		assert.Equal(t, map[string]string{
			"http.server.request.duration":   code,
			"http.server.request.body.size":  code,
			"http.server.response.body.size": code,
		}, points)
		rendered := spans.Render()
		assert.Contains(t, rendered, `http.response.status_code=INT64:"`+code+`"`)

		var entries strings.Builder
		for _, entry := range logs.All() {
			fmt.Fprintln(&entries, entry.Message, entry.ContextMap())
		}

		return res, rendered, entries.String()
	}

	t.Run("異常系", func(t *testing.T) {
		t.Run("4xxのステータスが全信号で一致し応答の内容を保つ", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			meta := apperror.NewMeta("EXAMPLE_CONFLICT", "exampleField").WithMessage("example message")

			res, spans, _ := serve(t, apperror.WithMeta(apperror.ErrConflict, meta), http.StatusConflict, "4xx")

			body := AssertErrorResponseBody(t, res, http.StatusConflict)
			assert.Equal(t, "EXAMPLE_CONFLICT", body.Code)
			assert.Equal(t, "example message", body.Message)
			require.NotNil(t, body.Details)
			assert.Equal(t, []string{"exampleField"}, *body.Details)
			assert.Contains(t, spans, ` kind=server status=Unset:"" `)
		})

		t.Run("5xxのステータスが全信号で一致する", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")

			res, spans, _ := serve(t, apperror.ErrUnavailable, http.StatusServiceUnavailable, "5xx")

			AssertErrorResponse(t, res, http.StatusServiceUnavailable)
			assert.Contains(t, spans, ` kind=server status=Error:"service unavailable" `)
		})

		t.Run("DBのエラーの説明は応答にもサーバーのspanにもログにも出ない", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			const value = "valuemark"
			failure := pgerror.NormalizeError(&pgconn.PgError{Severity: "ERROR", Code: "22003", Message: value, Detail: value})

			res, spans, logs := serve(t, failure, http.StatusInternalServerError, "5xx")

			body, err := io.ReadAll(res.Body)
			require.NoError(t, err)
			reread := *res
			reread.Body = io.NopCloser(bytes.NewReader(body))
			AssertErrorResponse(t, &reread, http.StatusInternalServerError)
			assert.NotContains(t, string(body), value)
			assert.NotContains(t, spans, value)
			assert.NotContains(t, logs, value)
			assert.Contains(t, spans, "ERROR (SQLSTATE 22003)")
			assert.Contains(t, logs, "ERROR (SQLSTATE 22003)")
			assert.Contains(t, logs, logging.InternalErrorKey+":")
			assert.Contains(t, logs, logging.InternalStackTraceKey+":")
		})

		t.Run("deadline超過の503が全信号で一致する", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")

			res, spans, _ := serve(t, context.DeadlineExceeded, http.StatusServiceUnavailable, "5xx")

			AssertErrorResponse(t, res, http.StatusServiceUnavailable)
			assert.Contains(t, spans, ` kind=server status=Error:"context deadline exceeded" `)
		})
	})
}

// 戻り値は応答を受けた後に呼び、応答ログが status で 1 件残ったことを検証します。
func useCompletionRecorders(
	t *testing.T, e *echo.Echo, method, route string, status int, statusClass string,
) func() {
	t.Helper()

	red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
	red.EXPECT().Observe(method, route, status, statusClass, gomock.Any()).Times(1)
	spec, err := validator.GetValidator()
	require.NoError(t, err)
	appCfg := config.NewApplicationConfig(config.MockConfigForTest(t))
	lf, redactor := logging.NewTestLogFieldBuilder(t), redaction.FromSpec(spec)
	logger, logs := logging.NewObservedTestLogger(t)
	UseAppErrorHandler(t, e,
		instrumentation.LoggingMiddleware(logger, lf, redactor).Middleware,
		instrumentation.HTTPRedMetricsMiddleware(red).Middleware,
		outbound.RecoveryMiddleware(logging.NewTestLogger(t), lf, appCfg, redactor).Middleware,
	)

	return func() {
		t.Helper()

		handled := logs.FilterMessage("request handled").All()
		require.Len(t, handled, 1)
		assert.EqualValues(t, status, handled[0].ContextMap()[logging.StatusKey])
	}
}

func TestResponseCompletionRecords(t *testing.T) {
	t.Parallel()

	const path = "/example"

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書く前のpanicは500でログとREDに1件ずつ残る", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			assertRecorded := useCompletionRecorders(t, e, http.MethodPost, path, http.StatusInternalServerError, "5xx")
			e.POST(path, func(*echo.Context) error { panic("synthetic panic") })

			res := StartServer(t, e).Do(http.MethodPost, path, http.NoBody, echo.MIMEApplicationJSON, nil)

			AssertErrorResponse(t, res, http.StatusInternalServerError)
			assertRecorded()
		})

		t.Run("書いた後のpanicは送ったステータスでログとREDに1件ずつ残る", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			assertRecorded := useCompletionRecorders(t, e, http.MethodPost, path, http.StatusOK, "2xx")
			e.POST(path, func(c *echo.Context) error {
				if err := c.String(http.StatusOK, "partial"); err != nil {
					return err
				}
				panic("synthetic panic")
			})

			res := StartServer(t, e).Do(http.MethodPost, path, http.NoBody, echo.MIMEApplicationJSON, nil)

			require.Equal(t, http.StatusOK, res.StatusCode)
			assertRecorded()
		})
	})
}

// guardedSignIns は、本番の Priority 順に並べた sign-ins と、検証の内側へ届いたかどうかを返します。
func guardedSignIns(
	t *testing.T, red redmetrics.Recorder, uc signinusecase.Usecase, authCalls int,
) (*echo.Echo, *atomic.Bool) {
	t.Helper()

	spec, err := validator.GetValidator()
	require.NoError(t, err)
	ctrl := gomock.NewController(t)
	authenticate, err := auth.NewAuthenticator(
		authmock.NewMockAuthenticator(ctrl), authmock.NewMockIdentityResolver(ctrl),
		[]auth.SchemeAuthenticator{mockBFF(t, authCalls)},
	)
	require.NoError(t, err)
	cfg := config.MockConfigForTest(t)
	logger, lf, redactor := logging.NewTestLogger(t), logging.NewTestLogFieldBuilder(t), redaction.FromSpec(spec)
	passed := new(atomic.Bool)

	e := echo.New()
	require.NoError(t, extension.ApplyPreMiddlewares(e, logger, []extension.PreMiddleware{
		inbound.BodyLimitPreMiddleware(config.NewServerConfig(cfg)).Middleware,
	}))
	UseAppErrorHandler(t, e,
		instrumentation.LoggingMiddleware(logger, lf, redactor).Middleware,
		outbound.ForceJSONMiddleware().Middleware,
		inbound.OpenAPIMiddleware(spec, nil, authenticate).Middleware,
		instrumentation.HTTPRedMetricsMiddleware(red).Middleware,
		security.CORSMiddleware(config.NewSecurityConfig(cfg)).Middleware,
		outbound.RecoveryMiddleware(logger, lf, config.NewApplicationConfig(cfg), redactor).Middleware,
		extension.UseMiddleware{
			Name: "passed", Priority: math.MaxInt,
			Middleware: func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c *echo.Context) error {
					passed.Store(true)

					return next(c)
				}
			},
		},
	)
	signin.BindHandler(e, observability.NewNoopTracerFactory(t), uc)

	return e, passed
}

func TestRejectedRequestMetrics(t *testing.T) {
	t.Parallel()

	credential := http.Header{serviceHeader: {serviceFixture}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検証と認証を通った応答も1件だけ計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe(http.MethodPost, signInsPath, http.StatusOK, "2xx", gomock.Any()).Times(1)
			uc := mock_signin.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().Start(gomock.Any(), gomock.Any()).Return(signinusecase.Result{
				Token: &signinboundary.Token{Value: "synthetic-api-token", Issuer: "example", Subject: "subject"},
			}, nil).Times(1)
			e, passed := guardedSignIns(t, red, uc, 1)

			res := StartServer(t, e).
				Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, credential)

			assert.Equal(t, http.StatusOK, res.StatusCode)
			assert.True(t, passed.Load())
			assert.Equal(t, "no-store", res.Header.Get(echo.HeaderCacheControl))
		})

		t.Run("CORSの事前確認は計上されない", func(t *testing.T) {
			t.Parallel()

			e, passed := guardedSignIns(t, mock_redmetrics.NewMockRecorder(gomock.NewController(t)), nil, 0)

			res := StartServer(t, e).Do(http.MethodOptions, signInsPath, http.NoBody, "", http.Header{
				echo.HeaderOrigin:                     {"https://example.com"},
				echo.HeaderAccessControlRequestMethod: {http.MethodPost},
			})

			assert.Equal(t, http.StatusNoContent, res.StatusCode)
			assert.Equal(t, "https://example.com", res.Header.Get(echo.HeaderAccessControlAllowOrigin))
			assert.False(t, passed.Load())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("specに無いパスの404はrouteがunknownで計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe(http.MethodGet, "unknown", http.StatusNotFound, "4xx", gomock.Any()).Times(1)
			e, passed := guardedSignIns(t, red, nil, 0)

			res := StartServer(t, e).Do(http.MethodGet, "/v1/no-such-path", http.NoBody, "", nil)

			AssertErrorResponse(t, res, http.StatusNotFound)
			assert.False(t, passed.Load())
			assert.Equal(t, "no-store", res.Header.Get(echo.HeaderCacheControl))
		})

		t.Run("specに無いメソッドの405はAllowを保って計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe(http.MethodGet, signInsPath, http.StatusMethodNotAllowed, "4xx", gomock.Any()).Times(1)
			e, passed := guardedSignIns(t, red, nil, 0)

			res := StartServer(t, e).Do(http.MethodGet, signInsPath, http.NoBody, "", nil)

			AssertErrorResponse(t, res, http.StatusMethodNotAllowed)
			assert.False(t, passed.Load())
			assert.Equal(t, []string{"OPTIONS, POST"}, res.Header.Values(echo.HeaderAllow))
		})

		t.Run("標準でないメソッドの405はotherで計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe("other", signInsPath, http.StatusMethodNotAllowed, "4xx", gomock.Any()).Times(1)
			e, passed := guardedSignIns(t, red, nil, 0)

			res := StartServer(t, e).Do("EXAMPLE", signInsPath, http.NoBody, "", nil)

			AssertErrorResponse(t, res, http.StatusMethodNotAllowed)
			assert.False(t, passed.Load())
		})

		t.Run("スキーマ違反の400が計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe(http.MethodPost, signInsPath, http.StatusBadRequest, "4xx", gomock.Any()).Times(1)
			e, passed := guardedSignIns(t, red, nil, 1)

			res := StartServer(t, e).
				Do(http.MethodPost, signInsPath, strings.NewReader(`{}`), echo.MIMEApplicationJSON, credential)

			AssertErrorResponse(t, res, http.StatusBadRequest)
			assert.False(t, passed.Load())
			assert.Equal(t, "no-store", res.Header.Get(echo.HeaderCacheControl))
		})

		t.Run("認証に失敗した401はハンドラへ届かず計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe(http.MethodPost, signInsPath, http.StatusUnauthorized, "4xx", gomock.Any()).Times(1)
			e, passed := guardedSignIns(t, red, mock_signin.NewMockUsecase(gomock.NewController(t)), 1)

			res := StartServer(t, e).
				Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, nil)

			AssertErrorResponse(t, res, http.StatusUnauthorized)
			assert.False(t, passed.Load())
			assert.Equal(t, "no-store", res.Header.Get(echo.HeaderCacheControl))
		})

		t.Run("試行制限の429はRetry-Afterを保って1件だけ計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().Observe(http.MethodPost, signInsPath, http.StatusTooManyRequests, "4xx", gomock.Any()).Times(1)
			uc := mock_signin.NewMockUsecase(gomock.NewController(t))
			uc.EXPECT().Start(gomock.Any(), gomock.Any()).
				Return(signinusecase.Result{}, &signinboundary.RateLimitError{Delay: 90 * time.Second}).Times(1)
			e, _ := guardedSignIns(t, red, uc, 1)

			res := StartServer(t, e).
				Do(http.MethodPost, signInsPath, strings.NewReader(startFixture), echo.MIMEApplicationJSON, credential)

			AssertErrorResponse(t, res, http.StatusTooManyRequests)
			assert.Equal(t, "90", res.Header.Get(echo.HeaderRetryAfter))
			assert.Equal(t, "no-store", res.Header.Get(echo.HeaderCacheControl))
		})

		t.Run("長さを知らせない本文が上限を超えた413は、認証もハンドラも呼ばずに計上される", func(t *testing.T) {
			t.Parallel()

			red := mock_redmetrics.NewMockRecorder(gomock.NewController(t))
			red.EXPECT().
				Observe(http.MethodPost, signInsPath, http.StatusRequestEntityTooLarge, "4xx", gomock.Any()).Times(1)
			e, passed := guardedSignIns(t, red, nil, 0)
			limit := config.NewServerConfig(config.MockConfigForTest(t)).BodyLimitMB() * 1_000_000
			body := io.NopCloser(strings.NewReader(`{"a":"` + strings.Repeat("a", limit) + `"}`))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, signInsPath, body)
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			res := httptest.NewRecorder()

			e.ServeHTTP(res, req)

			assert.Equal(t, http.StatusRequestEntityTooLarge, res.Code)
			assert.Contains(t, res.Body.String(), `"PAYLOAD_TOO_LARGE"`)
			assert.Contains(t, res.Body.String(), "送信する内容が大きすぎます。サイズを小さくして再度お試しください。")
			assert.Equal(t, "no-store", res.Header().Get(echo.HeaderCacheControl))
			assert.False(t, passed.Load())
		})

		t.Run("申告された長さが上限を超える本文の413は計上されない", func(t *testing.T) {
			t.Parallel()

			e, passed := guardedSignIns(t, mock_redmetrics.NewMockRecorder(gomock.NewController(t)), nil, 0)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, signInsPath, http.NoBody)
			req.ContentLength = math.MaxInt64
			res := httptest.NewRecorder()

			e.ServeHTTP(res, req)

			assert.Equal(t, http.StatusRequestEntityTooLarge, res.Code)
			assert.False(t, passed.Load())
		})
	})
}

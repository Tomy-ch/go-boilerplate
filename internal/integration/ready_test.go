package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/handler/ready"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/healthcheck"
	mock_healthcheck "go-boilerplate/internal/usecase/healthcheck/mock"
	"go-boilerplate/internal/usecase/healthcheck/query"
	mock_query "go-boilerplate/internal/usecase/healthcheck/query/mock"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestReady_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存が無ければGET /readyは200でokを返し、dependenciesを出さない", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_healthcheck.NewMockUsecase(ctrl)
			mockApp.EXPECT().CheckHealth(gomock.Any()).Return(&healthcheck.DTO{Status: healthcheck.Ok}, nil)

			ready.BindHandler(e, tf, mockApp)
			actual := StartServer(t, e).DoJSON(http.MethodGet, "/ready", nil, nil)

			require.Equal(t, http.StatusOK, actual.StatusCode)

			var body map[string]any
			require.NoError(t, json.NewDecoder(actual.Body).Decode(&body))
			assert.Equal(t, "ok", body["status"])
			assert.NotContains(t, body, "dependencies")
		})

		t.Run("縮退した依存があってもGET /readyは200で状態を並べる", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_healthcheck.NewMockUsecase(ctrl)
			mockApp.EXPECT().CheckHealth(gomock.Any()).Return(&healthcheck.DTO{
				Status: healthcheck.Degraded,
				Dependencies: []healthcheck.DependencyStatus{
					{Name: "realtime", Status: healthcheck.Degraded},
				},
			}, nil)

			ready.BindHandler(e, tf, mockApp)

			actual := StartServer(t, e).DoJSON(http.MethodGet, "/ready", nil, nil)

			require.Equal(t, http.StatusOK, actual.StatusCode)

			resBody, err := io.ReadAll(actual.Body)
			require.NoError(t, err)

			var body struct {
				Status       string `json:"status"`
				Dependencies []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"dependencies"`
			}
			require.NoError(t, json.Unmarshal(resBody, &body))
			assert.Equal(t, "degraded", body.Status)
			require.Len(t, body.Dependencies, 1)
			assert.Equal(t, "realtime", body.Dependencies[0].Name)
			assert.Equal(t, "degraded", body.Dependencies[0].Status)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DBが時間内に応答しなければGET /readyは503を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			tf := observability.NewNoopTracerFactory(t)

			db := mock_query.NewMockDBSystemCqrs(gomock.NewController(t))
			db.EXPECT().CheckDBHealth(gomock.Any()).DoAndReturn(func(ctx context.Context) (query.DBHealth, error) {
				<-ctx.Done()

				return query.DBHealth{}, pgerror.NormalizeError(ctx.Err())
			}).Times(1)

			ready.BindHandler(e, tf, healthcheck.New(db, tf, clocktest.NewMockClock(t, time.Time{}), nil))
			actual := StartServer(t, e).DoJSON(http.MethodGet, "/ready", nil, nil)

			errResp := AssertErrorResponseBody(t, actual, http.StatusServiceUnavailable)
			assert.Equal(t, "SERVICE_UNAVAILABLE", errResp.Code)
		})

		t.Run("DBの失敗に固有の分類が無ければGET /readyは500を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_healthcheck.NewMockUsecase(gomock.NewController(t))
			mockApp.EXPECT().CheckHealth(gomock.Any()).Return(nil, apperror.ErrInternal)

			ready.BindHandler(e, tf, mockApp)
			actual := StartServer(t, e).DoJSON(http.MethodGet, "/ready", nil, nil)

			errResp := AssertErrorResponseBody(t, actual, http.StatusInternalServerError)
			assert.Equal(t, "INTERNAL_ERROR", errResp.Code)
		})
	})
}

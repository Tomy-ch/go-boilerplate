package module

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/ctxhelper"
	streamauth "go-boilerplate/internal/controller/stream/auth"
	"go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	"go-boilerplate/internal/observability"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"
	mock_realtime "go-boilerplate/internal/usecase/realtime/mock"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_provideEventLogStore(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
	assert.NotNil(t, provideEventLogStore(testkit.NewTestClient(t), cfg, observability.NewNoopTracerFactory(t)))
}

func Test_provideInstanceLeaseStore(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
	assert.NotNil(t, provideInstanceLeaseStore(testkit.NewTestClient(t), cfg, observability.NewNoopTracerFactory(t)))
}

func Test_provideCursorValidator(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
	log := provideEventLogStore(testkit.NewTestClient(t), cfg, observability.NewNoopTracerFactory(t))
	assert.NotNil(
		t,
		provideCursorValidator(
			log,
			mock_clock.NewMockClock(gomock.NewController(t)),
			observability.NewNoopTracerFactory(t),
		),
	)
}

func Test_provideTicketVerifier(t *testing.T) {
	t.Parallel()

	cfg := config.NewRealtimeConfig(config.MockConfigForTest(t))
	store := provideStreamTicketStore(testkit.NewTestClient(t), cfg, observability.NewNoopTracerFactory(t))
	assert.NotNil(
		t,
		provideTicketVerifier(
			store,
			mock_clock.NewMockClock(gomock.NewController(t)),
			observability.NewNoopTracerFactory(t),
		),
	)
}

func Test_provideStreamTicketScheme(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("StreamTicket scheme を担当する認証器を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			v := mock_realtime.NewMockTicketVerifier(ctrl)
			v.EXPECT().Verify(gomock.Any(), "raw", rt.StreamID("d")).Return(rt.StreamGrant{Subject: "s"}, nil)

			s := provideStreamTicketScheme(v)
			assert.Equal(t, streamauth.SchemeName, s.Scheme())

			// 受け取った verifier がそのまま認証器に渡っていること（検証が mock に届く）。
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/streams/d?ticket=raw", nil)
			req = req.WithContext(ctxhelper.WithStreamGrant(req.Context()))
			in := &openapi3filter.AuthenticationInput{
				RequestValidationInput: &openapi3filter.RequestValidationInput{
					Request:    req,
					PathParams: map[string]string{"destination": "d"},
				},
				SecuritySchemeName: streamauth.SchemeName,
				SecurityScheme:     &openapi3.SecurityScheme{Type: "apiKey", In: "query", Name: "ticket"},
			}
			require.NoError(t, s.Authenticate(context.Background(), in))
		})
	})
}

func Test_provideReplayer(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, provideReplayer(
		mock_rt.NewMockEventLogStore(gomock.NewController(t)),
		observability.NewNoopTracerFactory(t),
	))
}

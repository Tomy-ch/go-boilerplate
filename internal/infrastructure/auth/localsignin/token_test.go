package localsignin

import (
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	httpmock "go-boilerplate/internal/infrastructure/httpclient/mock"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/signin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNew(t *testing.T) {
	t.Parallel()
	clk := testkit.NewMockClock(t, time.Time{})
	provider := New(nil, nil, clk, Config{Issuer: "http://localhost:2014/default", TokenURL: fixtureIssuerEndpoint.String()})
	require.NotNil(t, provider)
	assert.Equal(t, clk, provider.issuer.clock)
	assert.Equal(t, "http://localhost:2014/default", provider.issuer.issuer)
}

func TestNewProfile(t *testing.T) {
	t.Parallel()
	profile := NewProfile(fixtureIssuerEndpoint.String(), "localhost:2014")
	assert.Equal(t, 1, profile.Profile.MaxAttempts)
	assert.True(t, profile.Profile.AllowPrivateNetwork)
	assert.False(t, profile.Profile.PropagateTrace)
}

func TestRequiredDownstream(t *testing.T) {
	t.Parallel()
	assert.Equal(t, httpclient.Downstream("local_sign_in_issuer"), RequiredDownstream())
}

func Test_mockIssuer_issue(t *testing.T) {
	t.Parallel()
	client := httpmock.NewMockClient(gomock.NewController(t))
	client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(&httpclient.Response{
		Header: httpclient.Header{"Retry-After": {"7"}},
	}, apperror.ErrTooManyRequests)
	issuer := mockIssuer{client: client, clock: testkit.NewMockClock(t, time.Time{})}
	step, err := issuer.issue(t.Context(), "fixture-subject")
	require.ErrorIs(t, err, apperror.ErrTooManyRequests)
	var limited *signin.RateLimitError
	require.ErrorAs(t, err, &limited)
	assert.Equal(t, 7*time.Second, limited.Delay)
	assert.Nil(t, step.Token)
}

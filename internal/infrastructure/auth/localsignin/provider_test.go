package localsignin

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/httpclient"
	httpmock "go-boilerplate/internal/infrastructure/httpclient/mock"
	"go-boilerplate/internal/usecase/boundary/auth"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/signin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const fixturePassword = "fixture-input"

var fixtureIssuerEndpoint = url.URL{Scheme: "http", Host: "mock_auth_server:4000", Path: "/default/token"}

func TestProvider_Start(t *testing.T) {
	t.Parallel()

	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	const issuer = "http://localhost:2014/default"
	const token = "synthetic-access-token"
	newProvider := func(t *testing.T) (*Provider, *httpmock.MockClient, *authmock.MockAuthenticator) {
		t.Helper()
		ctrl := gomock.NewController(t)
		client := httpmock.NewMockClient(ctrl)
		verifier := authmock.NewMockAuthenticator(ctrl)
		cfg := Config{Issuer: issuer, TokenURL: fixtureIssuerEndpoint.String(), FixtureInput: fixturePassword}
		return New(client, verifier, testkit.NewMockClock(t, now), cfg), client, verifier
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("試験主体の発行と通常の検証を経て短い方の期限を返す", func(t *testing.T) {
			t.Parallel()
			p, client, verifier := newProvider(t)
			client.EXPECT().
				Do(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, req *httpclient.Request) (*httpclient.Response, error) {
					assert.Equal(t, fixtureIssuerEndpoint.String(), req.URL())
					assert.Equal(t, httpclient.MethodPost(), req.Method())
					assert.False(t, req.AllowRetry())
					values, err := url.ParseQuery(string(req.Body()))
					require.NoError(t, err)
					assert.Equal(t, "owner-login-unregistered", values.Get("username"))
					assert.NotEqual(t, fixturePassword, values.Get("password"))
					body, err := json.Marshal(map[string]any{"access_token": token, "expires_in": 120})
					require.NoError(t, err)
					return &httpclient.Response{Body: body}, nil
				})
			exp := now.Add(time.Minute)
			verified, err := auth.New("owner-login-unregistered", issuer, nil, map[string]any{"exp": float64(exp.Unix())})
			require.NoError(t, err)
			verifier.EXPECT().
				Authenticate(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, credential *auth.Credential) (*auth.Authn, error) {
					assert.Equal(t, token, credential.Token())
					return verified, nil
				})

			result, err := p.Start(t.Context(), signin.Credentials{LoginID: "unregistered@example.test", Password: fixturePassword})
			require.NoError(t, err)
			require.NotNil(t, result.Token)
			assert.Equal(t, exp, result.Token.ExpiresAt)
			assert.Equal(t, "owner-login-unregistered", result.Token.Subject)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("誤入力では発行先へ送らない", func(t *testing.T) {
			t.Parallel()
			p, _, _ := newProvider(t)
			_, err := p.Start(t.Context(), signin.Credentials{LoginID: "registered@example.test", Password: "wrong"})
			require.ErrorIs(t, err, signin.ErrRejected)
		})

		t.Run("検証済みでも期待した主体と違えば完了しない", func(t *testing.T) {
			t.Parallel()
			p, client, verifier := newProvider(t)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(&httpclient.Response{
				Body: []byte(`{"access_token":"synthetic-access-token","expires_in":120}`),
			}, nil)
			wrong, err := auth.New("different-subject", issuer, nil, map[string]any{"exp": float64(now.Add(time.Minute).Unix())})
			require.NoError(t, err)
			verifier.EXPECT().Authenticate(gomock.Any(), gomock.Any()).Return(wrong, nil)
			result, err := p.Start(t.Context(), signin.Credentials{LoginID: "registered@example.test", Password: fixturePassword})
			require.ErrorIs(t, err, signin.ErrProvider)
			assert.Nil(t, result.Token)
		})
	})
}

func TestProvider_Continue(t *testing.T) {
	t.Parallel()
	provider := &Provider{}
	ticket := signin.Ticket{Kind: signin.TOTP, State: "repeat"}
	result, err := provider.Continue(t.Context(), ticket, fixtureCode)
	require.NoError(t, err)
	require.NotNil(t, result.Ticket)
	assert.Nil(t, result.Token)
	assert.Equal(t, "registered", result.Ticket.State)
	denied, err := provider.Continue(t.Context(), signin.Ticket{Kind: signin.TOTP, State: "registered"}, "999999")
	require.ErrorIs(t, err, signin.ErrRejected)
	assert.Nil(t, denied.Token)
}

func Test_challenge(t *testing.T) {
	t.Parallel()
	deadline := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	step := challenge("fixture-state", deadline)
	require.NotNil(t, step.Ticket)
	assert.Equal(t, signin.Ticket{Kind: signin.TOTP, State: "fixture-state", ExpiresAt: deadline}, *step.Ticket)
	assert.Nil(t, step.Token)
}

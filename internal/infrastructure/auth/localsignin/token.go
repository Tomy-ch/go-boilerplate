package localsignin

import (
	"context"
	"encoding/json"
	"net/url"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/pkg/xerrors"

	jwt "github.com/golang-jwt/jwt/v5"
)

const (
	downstream    httpclient.Downstream = "local_sign_in_issuer"
	tokenEndpoint                       = "http://mock_auth_server:4000/default/token"
)

type mockIssuer struct {
	client        httpclient.Client
	authenticator auth.Authenticator
	clock         clock.Clock
	issuer        string
}

// New は、mock issuer のトークンを通常の認証器で検証するローカルプロバイダーを返します。
func New(client httpclient.Client, authenticator auth.Authenticator, clk clock.Clock, issuer string) *Provider {
	return &Provider{
		issuer: &mockIssuer{client: client, authenticator: authenticator, clock: clk, issuer: issuer},
		clock:  clk,
	}
}

// NewProfile は、mock の発行先に固定した HTTP 設定を返します。host をリクエストの Host に使います。
func NewProfile(host string) httpclient.DownstreamProfile {
	profile := httpclient.DefaultProfile().WithFixedAuthority(tokenEndpoint, host)
	profile.AllowPrivateNetwork = true
	profile.PropagateTrace = false
	profile.MaxAttempts = 1
	profile.OverallTimeout = 2 * time.Second
	profile.PerAttemptTimeout = 2 * time.Second
	profile.MaxResponseBytes = 32 * 1024
	return httpclient.DownstreamProfile{Name: downstream, Profile: profile}
}

// RequiredDownstream は、登録が必要なローカル用トークン発行先の名前を返します。
func RequiredDownstream() httpclient.Downstream { return downstream }

func (m *mockIssuer) issue(ctx context.Context, subject string) (signin.Step, error) {
	startedAt := m.clock.Now()
	form := url.Values{
		"grant_type": {"password"},
		"client_id":  {"go-boilerplate-client"},
		"username":   {subject},
		"password":   {"local-issuer-fixture"},
	}
	request := httpclient.NewRequest(httpclient.MethodPost(), downstream, tokenEndpoint,
		httpclient.WithHeader(httpclient.Header{"Content-Type": {"application/x-www-form-urlencoded"}}),
		httpclient.WithBody([]byte(form.Encode())),
	)
	resp, err := m.client.Do(ctx, request)
	if xerrors.Is(err, apperror.ErrTooManyRequests) && resp != nil {
		if delay, ok := resp.RetryAfter(m.clock.Now()); ok {
			return signin.Step{}, &signin.RateLimitError{Delay: delay}
		}
	}
	if xerrors.Is(err, apperror.ErrTooManyRequests) || xerrors.Is(err, apperror.ErrCanceled) {
		return signin.Step{}, err
	}
	if err != nil || resp == nil {
		return signin.Step{}, signin.ErrProvider
	}

	var body struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil || body.ExpiresIn <= 0 || body.ExpiresIn > 86400 {
		return signin.Step{}, signin.ErrProvider
	}
	cred, err := auth.NewCredential(auth.SchemeBearer, body.AccessToken)
	if err != nil {
		return signin.Step{}, signin.ErrProvider
	}
	verified, err := m.authenticator.Authenticate(ctx, cred)
	if err != nil || verified == nil || verified.Issuer() != m.issuer || verified.Subject() != subject {
		return signin.Step{}, signin.ErrProvider
	}
	deadline, err := jwt.MapClaims(verified.Claims()).GetExpirationTime()
	if err != nil || deadline == nil {
		return signin.Step{}, signin.ErrProvider
	}
	expiresAt := startedAt.Add(time.Duration(body.ExpiresIn) * time.Second)
	if deadline.Before(expiresAt) {
		expiresAt = deadline.Time
	}
	if !m.clock.Now().Before(expiresAt) {
		return signin.Step{}, signin.ErrProvider
	}
	return signin.Step{Token: &signin.Token{
		Value: cred.Token(), ExpiresAt: expiresAt.UTC(), Issuer: verified.Issuer(), Subject: verified.Subject(),
	}}, nil
}

// Package cognitosignin は Amazon Cognito の認証応答を共通サインイン契約に変換します。
package cognitosignin

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/pkg/xerrors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	jwt "github.com/golang-jwt/jwt/v5"
)

const (
	usernameParameter = "USERNAME"
	minSessionLength  = 20
	maxSessionLength  = 4096
)

var _ signin.Provider = (*Provider)(nil)

var errInvalidConfig = xerrors.New("invalid Cognito sign-in configuration")

// Config はユーザープール ID、アプリクライアント ID、トークンの発行者を指定します。
type Config struct {
	UserPoolID string
	ClientID   string
	Issuer     string
}

// Provider は Cognito のパスワード認証と TOTP チャレンジを扱います。
type Provider struct {
	client   Client
	verifier auth.Authenticator
	clock    clock.Clock
	config   Config
}

type continuationState struct {
	Username string `json:"username"`
	Session  string `json:"session"`
}

type authResponse struct {
	result     *types.AuthenticationResultType
	challenge  types.ChallengeNameType
	choices    []types.ChallengeNameType
	session    string
	parameters map[string]string
}

// New は必須の依存と設定値を検証して Provider を返します。
func New(client Client, verifier auth.Authenticator, clk clock.Clock, cfg Config) (*Provider, error) {
	if client == nil || verifier == nil || clk == nil ||
		strings.TrimSpace(cfg.UserPoolID) == "" || strings.TrimSpace(cfg.ClientID) == "" || strings.TrimSpace(cfg.Issuer) == "" {
		return nil, errInvalidConfig
	}
	return &Provider{client: client, verifier: verifier, clock: clk, config: cfg}, nil
}

// Start はログイン ID とパスワードで認証を開始し、検証済みのアクセストークンまたは TOTP チケットを返します。
func (p *Provider) Start(ctx context.Context, in signin.Credentials) (signin.Step, error) {
	startedAt := p.clock.Now()
	out, err := p.client.AdminInitiateAuth(ctx, &cognitoidentityprovider.AdminInitiateAuthInput{
		UserPoolId: aws.String(p.config.UserPoolID),
		ClientId:   aws.String(p.config.ClientID),
		AuthFlow:   types.AuthFlowTypeAdminUserPasswordAuth,
		AuthParameters: map[string]string{
			usernameParameter: in.LoginID,
			"PASSWORD":        in.Password,
		},
	})
	if err != nil {
		return signin.Step{}, normalizeError(ctx, err, false, p.clock.Now())
	}
	if out == nil {
		return signin.Step{}, signin.ErrProvider
	}
	return p.finish(ctx, startedAt, in.LoginID, authResponse{
		result: out.AuthenticationResult, challenge: out.ChallengeName, choices: out.AvailableChallenges,
		session: aws.ToString(out.Session), parameters: out.ChallengeParameters,
	})
}

// Continue は TOTP チケットとコードで認証を続け、検証済みのアクセストークンまたは次の TOTP チケットを返します。
func (p *Provider) Continue(ctx context.Context, ticket signin.Ticket, code string) (signin.Step, error) {
	if ticket.Kind != signin.TOTP {
		return signin.Step{}, signin.ErrUnsupported
	}
	startedAt := p.clock.Now()
	var state continuationState
	if (!ticket.ExpiresAt.IsZero() && !startedAt.Before(ticket.ExpiresAt)) ||
		json.Unmarshal([]byte(ticket.State), &state) != nil || !state.valid() {
		return signin.Step{}, signin.ErrExpired
	}
	out, err := p.client.AdminRespondToAuthChallenge(ctx, &cognitoidentityprovider.AdminRespondToAuthChallengeInput{
		UserPoolId:    aws.String(p.config.UserPoolID),
		ClientId:      aws.String(p.config.ClientID),
		ChallengeName: types.ChallengeNameTypeSoftwareTokenMfa,
		Session:       aws.String(state.Session),
		ChallengeResponses: map[string]string{
			usernameParameter:         state.Username,
			"SOFTWARE_TOKEN_MFA_CODE": code,
		},
	})
	if err != nil {
		return signin.Step{}, normalizeError(ctx, err, true, p.clock.Now())
	}
	if out == nil {
		return signin.Step{}, signin.ErrProvider
	}
	return p.finish(ctx, startedAt, state.Username, authResponse{
		result: out.AuthenticationResult, challenge: out.ChallengeName, choices: out.AvailableChallenges,
		session: aws.ToString(out.Session), parameters: out.ChallengeParameters,
	})
}

func (p *Provider) finish(ctx context.Context, startedAt time.Time, username string, out authResponse) (signin.Step, error) {
	if ctx.Err() != nil {
		return signin.Step{}, normalizeError(ctx, ctx.Err(), false, p.clock.Now())
	}
	if out.result != nil {
		if out.challenge != "" || len(out.choices) != 0 || out.session != "" || len(out.parameters) != 0 {
			return signin.Step{}, signin.ErrProvider
		}
		return p.verifyToken(ctx, startedAt, out.result)
	}
	if out.challenge == "" && len(out.choices) == 0 {
		return signin.Step{}, signin.ErrProvider
	}
	if out.challenge != types.ChallengeNameTypeSoftwareTokenMfa {
		return signin.Step{}, signin.ErrUnsupported
	}
	if len(out.choices) != 0 {
		return signin.Step{}, signin.ErrProvider
	}

	if returnedUsername := out.parameters[usernameParameter]; returnedUsername != "" {
		username = returnedUsername
	}
	state := continuationState{Username: username, Session: out.session}
	if !state.valid() {
		return signin.Step{}, signin.ErrProvider
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return signin.Step{}, signin.ErrProvider
	}
	return signin.Step{Ticket: &signin.Ticket{Kind: signin.TOTP, State: string(encoded)}}, nil
}

func (p *Provider) verifyToken(ctx context.Context, startedAt time.Time, result *types.AuthenticationResultType) (signin.Step, error) {
	credential, err := auth.NewCredential(auth.SchemeBearer, aws.ToString(result.AccessToken))
	if err != nil || result.ExpiresIn <= 0 {
		return signin.Step{}, signin.ErrProvider
	}
	verified, err := p.verifier.Authenticate(ctx, credential)
	if xerrors.Is(err, apperror.ErrCanceled) || xerrors.Is(ctx.Err(), context.Canceled) {
		return signin.Step{}, apperror.ErrCanceled
	}
	if err != nil || ctx.Err() != nil || verified == nil || verified.Issuer() != p.config.Issuer || verified.Subject() == "" {
		return signin.Step{}, signin.ErrProvider
	}
	deadline, err := jwt.MapClaims(verified.Claims()).GetExpirationTime()
	if err != nil || deadline == nil {
		return signin.Step{}, signin.ErrProvider
	}
	expiresAt := startedAt.Add(time.Duration(result.ExpiresIn) * time.Second)
	if deadline.Before(expiresAt) {
		expiresAt = deadline.Time
	}
	if !p.clock.Now().Before(expiresAt) {
		return signin.Step{}, signin.ErrProvider
	}
	return signin.Step{Token: &signin.Token{
		Value: credential.Token(), Issuer: verified.Issuer(), Subject: verified.Subject(), ExpiresAt: expiresAt.UTC(),
	}}, nil
}

func normalizeError(ctx context.Context, err error, continuation bool, now time.Time) error {
	if xerrors.Is(ctx.Err(), context.Canceled) || xerrors.Is(err, context.Canceled) {
		return apperror.ErrCanceled
	}
	if ctx.Err() != nil {
		return signin.ErrProvider
	}
	var apiErr smithy.APIError
	if !xerrors.As(err, &apiErr) {
		return signin.ErrProvider
	}
	switch apiErr.ErrorCode() {
	case "NotAuthorizedException", "UserNotFoundException":
		return signin.ErrRejected
	case "TooManyRequestsException":
		var responseErr *smithyhttp.ResponseError
		if xerrors.As(err, &responseErr) && responseErr.Response != nil && responseErr.Response.Response != nil {
			response := &httpclient.Response{Header: httpclient.Header(responseErr.Response.Header)}
			if delay, ok := response.RetryAfter(now); ok {
				return &signin.RateLimitError{Delay: delay}
			}
		}
		return apperror.ErrTooManyRequests
	case "CodeMismatchException":
		if continuation {
			return signin.ErrRejected
		}
	case "ExpiredCodeException":
		if continuation {
			return signin.ErrExpired
		}
	case "PasswordResetRequiredException", "UserNotConfirmedException":
		return signin.ErrUnsupported
	}
	return signin.ErrProvider
}

func (s continuationState) valid() bool {
	return strings.TrimSpace(s.Username) != "" &&
		len(s.Session) >= minSessionLength && len(s.Session) <= maxSessionLength &&
		strings.TrimSpace(s.Session) == s.Session
}

package cognitosignin

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	cognitomock "go-boilerplate/internal/infrastructure/auth/cognitosignin/mock"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	claimmock "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	boundary "go-boilerplate/internal/usecase/boundary/signin"
	txmock "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/signin"

	"github.com/aws/aws-sdk-go-v2/aws"
	cognito "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func newContinuationService(t *testing.T) (*signin.Service, *testkit.StepClock, *cognitomock.MockClient, *types.AuthenticationResultType) {
	t.Helper()
	ctrl := gomock.NewController(t)
	client := cognitomock.NewMockClient(ctrl)
	clock := testkit.NewStepClock(now, time.Minute)
	verifier, key := newVerifier(t, clock)
	provider, err := New(client, verifier, clock, config())
	require.NoError(t, err)

	claims := claimmock.NewMockStore(ctrl)
	claims.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil)
	manager := txmock.NewMockManager(ctrl)
	manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, operation func(context.Context) error) error { return operation(ctx) },
	)
	handles := []string{"gbp-continuation-first", "gbp-continuation-next"}
	service := signin.New(provider, clock, manager, claims, func() string {
		next := handles[0]
		handles = handles[1:]
		return next
	})
	token := issueToken(t, key, "at+jwt", audience, now.Add(time.Hour))
	return service, clock, client, &types.AuthenticationResultType{
		AccessToken: aws.String(token), ExpiresIn: 3600,
	}
}

func expectAnswer(client *cognitomock.MockClient, session, username string, out *cognito.AdminRespondToAuthChallengeOutput) {
	client.EXPECT().AdminRespondToAuthChallenge(gomock.Any(), &cognito.AdminRespondToAuthChallengeInput{
		UserPoolId:    aws.String(userPoolID),
		ClientId:      aws.String(clientID),
		ChallengeName: types.ChallengeNameTypeSoftwareTokenMfa,
		Session:       aws.String(session),
		ChallengeResponses: map[string]string{
			"USERNAME": username, "SOFTWARE_TOKEN_MFA_CODE": code,
		},
	}).Return(out, nil)
}

func startContinuation(t *testing.T) (*signin.Service, *testkit.StepClock, *cognitomock.MockClient, *types.AuthenticationResultType, signin.ContinueParams) {
	t.Helper()
	service, clk, client, authentication := newContinuationService(t)
	client.EXPECT().AdminInitiateAuth(gomock.Any(), gomock.Any()).Return(&cognito.AdminInitiateAuthOutput{
		ChallengeName:       types.ChallengeNameTypeSoftwareTokenMfa,
		ChallengeParameters: map[string]string{"USERNAME": "canonical-user"},
		Session:             aws.String(firstSession),
	}, nil)
	expectAnswer(client, firstSession, "canonical-user", &cognito.AdminRespondToAuthChallengeOutput{
		ChallengeName: types.ChallengeNameTypeSoftwareTokenMfa,
		Session:       aws.String(nextSession),
	})
	caller := boundary.Caller{Issuer: "bff-issuer", Subject: "bff-subject"}
	start, err := service.Start(t.Context(), signin.StartParams{
		Caller: caller, AttemptID: "attempt-one", Credentials: boundary.Credentials{LoginID: loginID},
	})
	require.NoError(t, err)
	require.NotNil(t, start.Challenge)
	require.NoError(t, clk.Sleep(t.Context(), time.Minute))

	input := signin.ContinueParams{
		Caller: caller, AttemptID: "attempt-one", Continuation: start.Challenge.Continuation, Kind: boundary.TOTP, Code: code,
	}
	next, err := service.Continue(t.Context(), input)
	require.NoError(t, err)
	require.NotNil(t, next.Challenge)
	assert.NotEqual(t, start.Challenge.Continuation, next.Challenge.Continuation)
	assert.Equal(t, now.Add(3*time.Minute), start.Challenge.ExpiresAt)
	assert.Equal(t, start.Challenge.ExpiresAt, next.Challenge.ExpiresAt)
	public, err := json.Marshal(next)
	require.NoError(t, err)
	assert.NotContains(t, string(public), firstSession)
	assert.NotContains(t, string(public), nextSession)
	assert.NotContains(t, string(public), "canonical-user")
	_, err = service.Continue(t.Context(), input)
	require.ErrorIs(t, err, boundary.ErrExpired)

	input.Continuation = next.Challenge.Continuation
	return service, clk, client, authentication, input
}
func TestProvider_WithSignInService(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("旧継続値を拒否して次の Session で認証を完了する", func(t *testing.T) {
			t.Parallel()
			service, _, client, authentication, input := startContinuation(t)
			expectAnswer(client, nextSession, "canonical-user", &cognito.AdminRespondToAuthChallengeOutput{
				AuthenticationResult: authentication,
			})
			complete, err := service.Continue(t.Context(), input)
			require.NoError(t, err)
			require.NotNil(t, complete.Token)
			assert.Equal(t, subject, complete.Token.Subject)
			assert.Nil(t, complete.Challenge)
		})

	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("継続値を更新しても元の試行開始から三分で失効する", func(t *testing.T) {
			t.Parallel()
			service, clk, _, _, input := startContinuation(t)
			require.NoError(t, clk.Sleep(t.Context(), time.Minute))
			require.NoError(t, clk.Sleep(t.Context(), time.Minute))
			_, err := service.Continue(t.Context(), input)
			require.ErrorIs(t, err, boundary.ErrExpired)
		})

	})

}

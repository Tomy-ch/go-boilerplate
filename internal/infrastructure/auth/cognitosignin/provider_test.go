package cognitosignin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	cognitomock "go-boilerplate/internal/infrastructure/auth/cognitosignin/mock"
	authmock "go-boilerplate/internal/usecase/boundary/auth/mock"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/pkg/xerrors"

	"github.com/aws/aws-sdk-go-v2/aws"
	cognito "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	issuer       = "https://issuer.example.test"
	audience     = "gbp-test"
	subject      = "cognito-subject"
	clientID     = "test-client"
	userPoolID   = "us-east-1_testpool"
	loginID      = "test-user"
	code         = "012345"
	firstSession = "fixture-session-for-first-challenge"
	nextSession  = "fixture-session-for-next-challenge"
)

var now = time.Date(2030, time.January, 15, 0, 0, 0, 0, time.UTC)

func config() Config {
	return Config{UserPoolID: userPoolID, ClientID: clientID, Issuer: issuer}
}

func newFixture(t *testing.T) (*Provider, *cognitomock.MockClient) {
	t.Helper()
	ctrl := gomock.NewController(t)
	client := cognitomock.NewMockClient(ctrl)
	provider, err := New(client, authmock.NewMockAuthenticator(ctrl), testkit.NewMockClock(t, now), config())
	require.NoError(t, err)
	return provider, client
}

func makeTicket(t *testing.T, username, session string) signin.Ticket {
	t.Helper()
	state, err := json.Marshal(continuationState{Username: username, Session: session})
	require.NoError(t, err)
	return signin.Ticket{Kind: signin.TOTP, State: string(state)}
}

func TestNew(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("構成と依存が揃っていれば保持する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := cognitomock.NewMockClient(ctrl)
			verifier := authmock.NewMockAuthenticator(ctrl)
			clk := testkit.NewMockClock(t, now)
			cfg := config()
			provider, err := New(client, verifier, clk, cfg)
			require.NoError(t, err)
			require.NotNil(t, provider)
			assert.Same(t, client, provider.client)
			assert.Same(t, verifier, provider.verifier)
			assert.Equal(t, clk, provider.clock)
			assert.Equal(t, cfg, provider.config)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("SDK クライアントが欠けていれば構成エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			verifier := authmock.NewMockAuthenticator(ctrl)
			clk := testkit.NewMockClock(t, now)
			cfg := config()
			provider, err := New(nil, verifier, clk, cfg)
			require.ErrorIs(t, err, errInvalidConfig)
			assert.Nil(t, provider)
		})
		t.Run("認証器が欠けていれば構成エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := cognitomock.NewMockClient(ctrl)
			clk := testkit.NewMockClock(t, now)
			cfg := config()
			provider, err := New(client, nil, clk, cfg)
			require.ErrorIs(t, err, errInvalidConfig)
			assert.Nil(t, provider)
		})
		t.Run("時計が欠けていれば構成エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := cognitomock.NewMockClient(ctrl)
			verifier := authmock.NewMockAuthenticator(ctrl)
			cfg := config()
			provider, err := New(client, verifier, nil, cfg)
			require.ErrorIs(t, err, errInvalidConfig)
			assert.Nil(t, provider)
		})
		t.Run("ユーザープール ID が欠けていれば構成エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := cognitomock.NewMockClient(ctrl)
			verifier := authmock.NewMockAuthenticator(ctrl)
			clk := testkit.NewMockClock(t, now)
			provider, err := New(client, verifier, clk, Config{ClientID: clientID, Issuer: issuer})
			require.ErrorIs(t, err, errInvalidConfig)
			assert.Nil(t, provider)
		})
		t.Run("クライアント ID が欠けていれば構成エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := cognitomock.NewMockClient(ctrl)
			verifier := authmock.NewMockAuthenticator(ctrl)
			clk := testkit.NewMockClock(t, now)
			provider, err := New(client, verifier, clk, Config{UserPoolID: userPoolID, Issuer: issuer})
			require.ErrorIs(t, err, errInvalidConfig)
			assert.Nil(t, provider)
		})
		t.Run("issuer が欠けていれば構成エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := cognitomock.NewMockClient(ctrl)
			verifier := authmock.NewMockAuthenticator(ctrl)
			clk := testkit.NewMockClock(t, now)
			provider, err := New(client, verifier, clk, Config{UserPoolID: userPoolID, ClientID: clientID, Issuer: " "})
			require.ErrorIs(t, err, errInvalidConfig)
			assert.Nil(t, provider)
		})
	})
}

func Test_continuationState_valid(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Session が下限と一致する場合は受理する", func(t *testing.T) {
			t.Parallel()
			state := continuationState{Username: loginID, Session: strings.Repeat("s", minSessionLength)}
			assert.True(t, state.valid())
		})
		t.Run("Session が上限と一致する場合は受理する", func(t *testing.T) {
			t.Parallel()
			state := continuationState{Username: loginID, Session: strings.Repeat("s", maxSessionLength)}
			assert.True(t, state.valid())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("USERNAME が空白のみの場合は拒否する", func(t *testing.T) {
			t.Parallel()
			state := continuationState{Username: " ", Session: firstSession}
			assert.False(t, state.valid())
		})
		t.Run("Session が下限未満の場合は拒否する", func(t *testing.T) {
			t.Parallel()
			state := continuationState{Username: loginID, Session: strings.Repeat("s", minSessionLength-1)}
			assert.False(t, state.valid())
		})
		t.Run("Session が上限を超える場合は拒否する", func(t *testing.T) {
			t.Parallel()
			state := continuationState{Username: loginID, Session: strings.Repeat("s", maxSessionLength+1)}
			assert.False(t, state.valid())
		})
		t.Run("Session の先頭に空白がある場合は拒否する", func(t *testing.T) {
			t.Parallel()
			state := continuationState{Username: loginID, Session: " " + firstSession}
			assert.False(t, state.valid())
		})
	})
}

func TestProvider_Start(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("資格情報を送信して TOTP チケットを返す", func(t *testing.T) {
			t.Parallel()
			provider, client := newFixture(t)
			credentials := signin.Credentials{LoginID: loginID, Password: "fixture-password"}
			client.EXPECT().AdminInitiateAuth(gomock.Any(), &cognito.AdminInitiateAuthInput{
				UserPoolId:     aws.String(userPoolID),
				ClientId:       aws.String(clientID),
				AuthFlow:       types.AuthFlowTypeAdminUserPasswordAuth,
				AuthParameters: map[string]string{"USERNAME": loginID, "PASSWORD": credentials.Password},
			}).Return(&cognito.AdminInitiateAuthOutput{
				ChallengeName: types.ChallengeNameTypeSoftwareTokenMfa,
				Session:       aws.String(firstSession),
			}, nil)

			step, err := provider.Start(t.Context(), credentials)
			require.NoError(t, err)
			want := makeTicket(t, loginID, firstSession)
			assert.Equal(t, signin.Step{Ticket: &want}, step)
		})
		t.Run("SDK 呼び出し中の経過時間をトークンの有効期間に含める", func(t *testing.T) {
			t.Parallel()
			clk := testkit.NewStepClock(now, 10*time.Second)
			verifier, key := newVerifier(t, clk)
			client := cognitomock.NewMockClient(gomock.NewController(t))
			provider, err := New(client, verifier, clk, config())
			require.NoError(t, err)
			token := issueToken(t, key, "at+jwt", audience, now.Add(time.Minute))
			client.EXPECT().AdminInitiateAuth(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ *cognito.AdminInitiateAuthInput, _ ...func(*cognito.Options)) (*cognito.AdminInitiateAuthOutput, error) {
					require.NoError(t, clk.Sleep(ctx, 10*time.Second))
					return &cognito.AdminInitiateAuthOutput{AuthenticationResult: &types.AuthenticationResultType{
						AccessToken: aws.String(token), ExpiresIn: 30,
					}}, nil
				},
			)

			step, err := provider.Start(t.Context(), signin.Credentials{LoginID: loginID})
			require.NoError(t, err)
			assert.Equal(t, signin.Step{Token: &signin.Token{
				Value: token, Issuer: issuer, Subject: subject, ExpiresAt: now.Add(30 * time.Second),
			}}, step)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("SDK 応答が無い場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			provider, client := newFixture(t)
			client.EXPECT().AdminInitiateAuth(gomock.Any(), gomock.Any()).Return(nil, nil)
			step, err := provider.Start(t.Context(), signin.Credentials{LoginID: loginID})
			require.ErrorIs(t, err, signin.ErrProvider)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("SDK が資格情報を拒否した場合は秘密を含まないエラーを返す", func(t *testing.T) {
			t.Parallel()
			provider, client := newFixture(t)
			credentials := signin.Credentials{LoginID: loginID, Password: "fixture-password"}
			upstream := &types.NotAuthorizedException{Message: aws.String(credentials.Password)}
			client.EXPECT().AdminInitiateAuth(gomock.Any(), gomock.Any()).Return(nil, upstream)
			step, err := provider.Start(t.Context(), credentials)
			require.ErrorIs(t, err, signin.ErrRejected)
			require.NotErrorIs(t, err, upstream)
			assert.NotContains(t, err.Error(), credentials.Password)
			assert.Equal(t, signin.Step{}, step)
		})
	})
}

func TestProvider_Continue(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("次の TOTP が必要なら上流が返した Session に更新する", func(t *testing.T) {
			t.Parallel()
			provider, client := newFixture(t)
			ticket := makeTicket(t, loginID, firstSession)
			expectAnswer(client, firstSession, loginID, &cognito.AdminRespondToAuthChallengeOutput{
				ChallengeName: types.ChallengeNameTypeSoftwareTokenMfa,
				Session:       aws.String(nextSession),
			})
			step, err := provider.Continue(t.Context(), ticket, code)
			require.NoError(t, err)
			want := makeTicket(t, loginID, nextSession)
			assert.Equal(t, signin.Step{Ticket: &want}, step)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("期限ちょうどで上流を呼ばない", func(t *testing.T) {
			t.Parallel()
			provider, _ := newFixture(t)
			ticket := makeTicket(t, loginID, firstSession)
			ticket.ExpiresAt = now
			step, err := provider.Continue(t.Context(), ticket, code)
			require.ErrorIs(t, err, signin.ErrExpired)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("状態が JSON として無効なら上流を呼ばない", func(t *testing.T) {
			t.Parallel()
			provider, _ := newFixture(t)
			ticket := signin.Ticket{Kind: signin.TOTP, State: "broken"}
			step, err := provider.Continue(t.Context(), ticket, code)
			require.ErrorIs(t, err, signin.ErrExpired)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("状態に Session がなければ上流を呼ばない", func(t *testing.T) {
			t.Parallel()
			provider, _ := newFixture(t)
			ticket := makeTicket(t, loginID, "")
			step, err := provider.Continue(t.Context(), ticket, code)
			require.ErrorIs(t, err, signin.ErrExpired)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("未対応の入力種別は上流へ渡さない", func(t *testing.T) {
			t.Parallel()
			provider, _ := newFixture(t)
			ticket := signin.Ticket{Kind: "sms"}
			step, err := provider.Continue(t.Context(), ticket, code)
			require.ErrorIs(t, err, signin.ErrUnsupported)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("SDK 応答が無い場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			provider, client := newFixture(t)
			ticket := makeTicket(t, loginID, firstSession)
			expectAnswer(client, firstSession, loginID, nil)
			step, err := provider.Continue(t.Context(), ticket, code)
			require.ErrorIs(t, err, signin.ErrProvider)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("SDK のコード不一致を秘密を含まない拒否として扱う", func(t *testing.T) {
			t.Parallel()
			provider, client := newFixture(t)
			ticket := makeTicket(t, loginID, firstSession)
			upstream := &types.CodeMismatchException{Message: aws.String(firstSession)}
			client.EXPECT().AdminRespondToAuthChallenge(gomock.Any(), gomock.Any()).Return(nil, upstream)
			step, err := provider.Continue(t.Context(), ticket, code)
			require.ErrorIs(t, err, signin.ErrRejected)
			require.NotErrorIs(t, err, upstream)
			assert.NotContains(t, err.Error(), firstSession)
			assert.Equal(t, signin.Step{}, step)
		})
	})
}

func Test_Provider_finish(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("上流が返した USERNAME を TOTP チケットに保持する", func(t *testing.T) {
			t.Parallel()
			provider, _ := newFixture(t)
			out := authResponse{
				challenge:  types.ChallengeNameTypeSoftwareTokenMfa,
				session:    firstSession,
				parameters: map[string]string{"USERNAME": "canonical-user"},
			}
			step, err := provider.finish(t.Context(), now, loginID, out)
			require.NoError(t, err)
			want := makeTicket(t, "canonical-user", firstSession)
			assert.Equal(t, signin.Step{Ticket: &want}, step)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("キャンセル後に TOTP チケットを発行しない", func(t *testing.T) {
			t.Parallel()
			provider, _ := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			out := authResponse{challenge: types.ChallengeNameTypeSoftwareTokenMfa, session: firstSession}
			step, err := provider.finish(ctx, now, loginID, out)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("応答が空の場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{}, signin.ErrProvider)
		})
		t.Run("MFA 初期設定は未対応を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{challenge: types.ChallengeNameTypeMfaSetup}, signin.ErrUnsupported)
		})
		t.Run("未知のチャレンジは未対応を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{challenge: "UNKNOWN"}, signin.ErrUnsupported)
		})
		t.Run("認証方式の選択は未対応を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{choices: []types.ChallengeNameType{types.ChallengeNameTypeSoftwareTokenMfa}}, signin.ErrUnsupported)
		})
		t.Run("TOTP の Session が欠けていれば上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{challenge: types.ChallengeNameTypeSoftwareTokenMfa}, signin.ErrProvider)
		})
		t.Run("TOTP と認証方式の選択が混在する場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(
				t,
				authResponse{
					challenge: types.ChallengeNameTypeSoftwareTokenMfa,
					session:   firstSession,
					choices:   []types.ChallengeNameType{types.ChallengeNameTypeSoftwareTokenMfa},
				},
				signin.ErrProvider,
			)
		})
		t.Run("認証成功と次の入力が混在する場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{result: validAuthResult(), challenge: types.ChallengeNameTypeSoftwareTokenMfa}, signin.ErrProvider)
		})
		t.Run("認証成功とチャレンジのパラメーターが混在する場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{result: validAuthResult(), parameters: map[string]string{"USERNAME": loginID}}, signin.ErrProvider)
		})
		t.Run("認証成功と Session が混在する場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(t, authResponse{result: validAuthResult(), session: firstSession}, signin.ErrProvider)
		})
		t.Run("認証成功と認証方式の選択が混在する場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireFinishError(
				t,
				authResponse{result: validAuthResult(), choices: []types.ChallengeNameType{types.ChallengeNameTypeSoftwareTokenMfa}},
				signin.ErrProvider,
			)
		})
	})
}

func requireFinishError(t *testing.T, out authResponse, want error) {
	t.Helper()
	provider, _ := newFixture(t)
	step, err := provider.finish(t.Context(), now, loginID, out)
	require.ErrorIs(t, err, want)
	assert.Equal(t, signin.Step{}, step)
}

func validAuthResult() *types.AuthenticationResultType {
	return &types.AuthenticationResultType{AccessToken: aws.String("fixture-access-token"), ExpiresIn: 60}
}

func Test_normalizeError(t *testing.T) {
	t.Parallel()
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("上流が資格情報を拒否した場合は拒否を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.NotAuthorizedException{Message: aws.String(firstSession)}, false, signin.ErrRejected)
		})
		t.Run("上流がアカウントを見つけられない場合は拒否を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.UserNotFoundException{}, false, signin.ErrRejected)
		})
		t.Run("認証開始のコード不一致は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.CodeMismatchException{}, false, signin.ErrProvider)
		})
		t.Run("認証継続のコード不一致は拒否を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.CodeMismatchException{}, true, signin.ErrRejected)
		})
		t.Run("認証開始のコード期限切れは上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.ExpiredCodeException{}, false, signin.ErrProvider)
		})
		t.Run("認証継続のコード期限切れは期限切れを返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.ExpiredCodeException{}, true, signin.ErrExpired)
		})
		t.Run("ユーザー確認が未完了なら未対応を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.UserNotConfirmedException{}, false, signin.ErrUnsupported)
		})
		t.Run("パスワードリセットが必要なら未対応を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &types.PasswordResetRequiredException{}, false, signin.ErrUnsupported)
		})
		t.Run("未知の API エラーは上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, &smithy.GenericAPIError{Code: "Unknown", Message: firstSession}, false, signin.ErrProvider)
		})
		t.Run("SDK の通信エラーは上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, xerrors.New(firstSession), false, signin.ErrProvider)
		})
		t.Run("SDK がキャンセルを返した場合はキャンセルを返す", func(t *testing.T) {
			t.Parallel()
			requireNormalizedError(t, context.Canceled, false, apperror.ErrCanceled)
		})
		t.Run("呼び出し元がキャンセルした場合は上流エラーより優先する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err := normalizeError(ctx, &types.NotAuthorizedException{}, false, now)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
		t.Run("呼び出し元の期限超過は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
			defer cancel()
			err := normalizeError(ctx, &types.NotAuthorizedException{}, false, now)
			require.ErrorIs(t, err, signin.ErrProvider)
		})
		t.Run("上流 HTTP 応答が無い試行制限は待ち時間を返さない", func(t *testing.T) {
			t.Parallel()
			err := normalizeError(t.Context(), &types.TooManyRequestsException{}, false, now)
			assert.Same(t, apperror.ErrTooManyRequests, err)
		})
		t.Run("Retry-After が無い試行制限は待ち時間を返さない", func(t *testing.T) {
			t.Parallel()
			err := normalizeError(t.Context(), throttledResponse(t), false, now)
			assert.Same(t, apperror.ErrTooManyRequests, err)
		})
		t.Run("Retry-After が無効な試行制限は待ち時間を返さない", func(t *testing.T) {
			t.Parallel()
			upstream := throttledResponse(t)
			upstream.Response.Header.Set("Retry-After", "invalid")
			err := normalizeError(t.Context(), upstream, false, now)
			assert.Same(t, apperror.ErrTooManyRequests, err)
		})
		t.Run("Retry-After の秒数を試行制限の待ち時間にする", func(t *testing.T) {
			t.Parallel()
			requireRateLimitDelay(t, "30", 30*time.Second)
		})
		t.Run("Retry-After の HTTP 日付から試行制限の待ち時間を計算する", func(t *testing.T) {
			t.Parallel()
			requireRateLimitDelay(t, "Tue, 15 Jan 2030 00:01:30 GMT", 90*time.Second)
		})
	})
}

func requireNormalizedError(t *testing.T, upstream error, continuation bool, want error) {
	t.Helper()
	err := normalizeError(t.Context(), upstream, continuation, now)
	require.ErrorIs(t, err, want)
	require.NotErrorIs(t, err, upstream)
	assert.NotContains(t, err.Error(), firstSession)
}

func throttledResponse(t *testing.T) *smithyhttp.ResponseError {
	t.Helper()
	response, err := (smithyhttp.NopClient{}).Do(nil)
	require.NoError(t, err)
	response.StatusCode = 400
	return &smithyhttp.ResponseError{
		Response: &smithyhttp.Response{Response: response},
		Err:      &types.TooManyRequestsException{Message: aws.String(firstSession)},
	}
}

func requireRateLimitDelay(t *testing.T, retryAfter string, want time.Duration) {
	t.Helper()
	upstream := throttledResponse(t)
	upstream.Response.Header.Set("Retry-After", retryAfter)
	err := normalizeError(t.Context(), upstream, false, now)
	require.ErrorIs(t, err, apperror.ErrTooManyRequests)
	var limited *signin.RateLimitError
	require.ErrorAs(t, err, &limited)
	assert.Equal(t, want, limited.Delay)
	require.NotErrorIs(t, err, upstream)
	assert.NotContains(t, err.Error(), firstSession)
}

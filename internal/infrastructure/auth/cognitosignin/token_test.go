package cognitosignin

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	cognitomock "go-boilerplate/internal/infrastructure/auth/cognitosignin/mock"
	"go-boilerplate/internal/infrastructure/auth/jwt"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/signin"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func newVerifier(t *testing.T, clk clock.Clock) (auth.Authenticator, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	verifier, err := jwt.New(jwt.Params{
		PublicKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})),
		Issuer:       issuer,
		Audience:     audience,
		ExpectedType: "at+jwt",
		Clock:        clk,
	})
	require.NoError(t, err)
	return verifier, key
}

func issueToken(t *testing.T, key *rsa.PrivateKey, typ, aud string, expiresAt time.Time) string {
	t.Helper()
	claims := jwtlib.MapClaims{"iss": issuer, "aud": aud, "sub": subject}
	if !expiresAt.IsZero() {
		claims["exp"] = jwtlib.NewNumericDate(expiresAt)
	}
	token := jwtlib.NewWithClaims(jwtlib.SigningMethodRS256, claims)
	token.Header["typ"] = typ
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

func verifyFixture(t *testing.T, clk clock.Clock) (*Provider, *rsa.PrivateKey) {
	t.Helper()
	verifier, key := newVerifier(t, clk)
	client := cognitomock.NewMockClient(gomock.NewController(t))
	provider, err := New(client, verifier, clk, config())
	require.NoError(t, err)
	return provider, key
}

func requireTokenError(t *testing.T, typ, aud string, expiry time.Time, lifetime int32) {
	t.Helper()
	provider, key := verifyFixture(t, testkit.NewMockClock(t, now))
	token := issueToken(t, key, typ, aud, expiry)
	step, err := provider.verifyToken(t.Context(), now, &types.AuthenticationResultType{
		AccessToken: aws.String(token), ExpiresIn: lifetime,
	})
	require.ErrorIs(t, err, signin.ErrProvider)
	assert.Equal(t, signin.Step{}, step)
}

func Test_Provider_verifyToken(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検証済み JWT の期限が先ならその期限を返す", func(t *testing.T) {
			t.Parallel()
			provider, key := verifyFixture(t, testkit.NewMockClock(t, now))
			token := issueToken(t, key, "at+jwt", audience, now.Add(time.Minute))

			step, err := provider.verifyToken(t.Context(), now, &types.AuthenticationResultType{
				AccessToken: aws.String(token), IdToken: aws.String("id-token-fixture"), RefreshToken: aws.String("refresh-token-fixture"),
				ExpiresIn: 120,
			})
			require.NoError(t, err)
			assert.Equal(t, signin.Step{Token: &signin.Token{
				Value: token, Issuer: issuer, Subject: subject, ExpiresAt: now.Add(time.Minute),
			}}, step)
		})
		t.Run("ExpiresIn が短い場合は SDK 呼び出し開始時点から期限を計算する", func(t *testing.T) {
			t.Parallel()
			clk := testkit.NewStepClock(now, 10*time.Second)
			provider, key := verifyFixture(t, clk)
			token := issueToken(t, key, "at+jwt", audience, now.Add(time.Minute))
			require.NoError(t, clk.Sleep(t.Context(), 10*time.Second))
			step, err := provider.verifyToken(t.Context(), now, &types.AuthenticationResultType{
				AccessToken: aws.String(token), IdToken: aws.String("id-token-fixture"), RefreshToken: aws.String("refresh-token-fixture"),
				ExpiresIn: 30,
			})
			require.NoError(t, err)
			assert.Equal(t, signin.Step{Token: &signin.Token{
				Value: token, Issuer: issuer, Subject: subject, ExpiresAt: now.Add(30 * time.Second),
			}}, step)
		})

	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("JWT が期限ちょうどなら上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireTokenError(t, "at+jwt", audience, now, 60)
		})
		t.Run("JWT に期限が無い場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireTokenError(t, "at+jwt", audience, time.Time{}, 60)
		})
		t.Run("ExpiresIn が無い場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireTokenError(t, "at+jwt", audience, now.Add(time.Minute), 0)
		})
		t.Run("異なる audience の JWT は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireTokenError(t, "at+jwt", "another-service", now.Add(time.Minute), 60)
		})
		t.Run("AccessToken 欄の ID Token は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			requireTokenError(t, "JWT", audience, now.Add(time.Minute), 60)
		})
		t.Run("ID Token だけを返した場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			provider, key := verifyFixture(t, testkit.NewMockClock(t, now))
			token := issueToken(t, key, "at+jwt", audience, now.Add(time.Minute))
			step, err := provider.verifyToken(t.Context(), now, &types.AuthenticationResultType{
				IdToken: aws.String(token), ExpiresIn: 60,
			})
			require.ErrorIs(t, err, signin.ErrProvider)
			assert.Equal(t, signin.Step{}, step)
		})
		t.Run("SDK の有効期間が既に尽きた場合は上流障害を返す", func(t *testing.T) {
			t.Parallel()
			clk := testkit.NewStepClock(now, 30*time.Second)
			provider, key := verifyFixture(t, clk)
			token := issueToken(t, key, "at+jwt", audience, now.Add(time.Minute))
			require.NoError(t, clk.Sleep(t.Context(), 30*time.Second))
			step, err := provider.verifyToken(t.Context(), now, &types.AuthenticationResultType{
				AccessToken: aws.String(token), ExpiresIn: 30,
			})
			require.ErrorIs(t, err, signin.ErrProvider)
			assert.Equal(t, signin.Step{}, step)
		})

	})

}

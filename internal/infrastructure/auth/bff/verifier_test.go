package bff

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/signin"

	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifier_Verify(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	verifier, err := New(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), testkit.NewMockClock(t, now))
	require.NoError(t, err)

	claims := jwt.RegisteredClaims{
		Issuer: Issuer, Subject: Subject, Audience: jwt.ClaimStrings{Audience},
		IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("署名と呼出元を確認した短命トークンを受け付ける", func(t *testing.T) {
			t.Parallel()
			raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
			require.NoError(t, err)
			caller, err := verifier.Verify(t.Context(), raw)
			require.NoError(t, err)
			assert.Equal(t, signin.Caller{Issuer: Issuer, Subject: Subject}, caller)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("別用途の署名済みトークンは拒否する", func(t *testing.T) {
			t.Parallel()
			wrong := claims
			wrong.Audience = jwt.ClaimStrings{"go-boilerplate-api"}
			raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, wrong).SignedString(key)
			require.NoError(t, err)
			_, err = verifier.Verify(t.Context(), raw)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})
		t.Run("時刻条件に足りないクレームと長命の資格情報は拒否する", func(t *testing.T) {
			t.Parallel()
			missing := claims
			missing.NotBefore = nil
			raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, missing).SignedString(key)
			require.NoError(t, err)
			_, err = verifier.Verify(t.Context(), raw)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)

			long := claims
			long.ExpiresAt = jwt.NewNumericDate(now.Add(time.Minute + time.Second))
			raw, err = jwt.NewWithClaims(jwt.SigningMethodRS256, long).SignedString(key)
			require.NoError(t, err)
			_, err = verifier.Verify(t.Context(), raw)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})
	})
}

func TestNew(t *testing.T) {
	t.Parallel()
	_, err := New([]byte("invalid public key"), testkit.NewMockClock(t, time.Time{}))
	require.ErrorIs(t, err, errInvalidPublicKey)
}

func Test_validLifetime(t *testing.T) {
	t.Parallel()
	at := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	claims := jwt.RegisteredClaims{
		IssuedAt: jwt.NewNumericDate(at), ExpiresAt: jwt.NewNumericDate(at.Add(time.Minute)),
		NotBefore: jwt.NewNumericDate(at),
	}
	assert.True(t, validLifetime(claims))
	claims.NotBefore = claims.ExpiresAt
	assert.False(t, validLifetime(claims))
}

package jwt

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	mock_httpclient "go-boilerplate/internal/infrastructure/httpclient/mock"
)

// testAllowedAlgs は parseJWKSKeys に渡す許可署名アルゴリズムです。
var testAllowedAlgs = []string{"RS256"}

func TestNewDownstreamProfile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外部 IdP へ相関 ID を漏らさないよう trace を伝搬しない設定になる", func(t *testing.T) {
			t.Parallel()
			assert.False(t, NewDownstreamProfile(false).Profile.PropagateTrace)
		})

		t.Run("allowPrivateNetwork 引数が Profile.AllowPrivateNetwork に反映される", func(t *testing.T) {
			t.Parallel()
			assert.False(t, NewDownstreamProfile(false).Profile.AllowPrivateNetwork)
			assert.True(t, NewDownstreamProfile(true).Profile.AllowPrivateNetwork)
		})

		t.Run("認証ホットパス向けに全体タイムアウト・試行回数・応答上限を絞る", func(t *testing.T) {
			t.Parallel()
			p := NewDownstreamProfile(false).Profile
			assert.Equal(t, jwksOverallTimeout, p.OverallTimeout)
			assert.Equal(t, jwksMaxAttempts, p.MaxAttempts)
			assert.Equal(t, int64(jwksMaxResponseBytes), p.MaxResponseBytes)
		})

		t.Run("Name が jwks downstream になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, RequiredDownstream(), NewDownstreamProfile(false).Name)
		})
	})
}

func TestRequiredDownstream(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("jwks downstream を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, httpclient.Downstream("jwks"), RequiredDownstream())
		})
	})
}

func Test_jwksResolver_fetch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得したレスポンスボディを kid→公開鍵へパースする", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(
				stubJWKSClient(t, jwksPublicJSON(t, &key.PublicKey)),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				newFakeClock(fixedNow),
				nil,
			)

			keys, err := r.fetch(context.Background())
			require.NoError(t, err)
			assert.Contains(t, keys, testKID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpclient がエラーを返す場合はそのまま原因を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			keys, err := r.fetch(context.Background())
			assert.Nil(t, keys)
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("JSON が不正な本文は 1 回だけ計上する", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(
				rejectedBodyClient(t, []byte("{")), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil,
			)

			keys, err := r.fetch(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.Nil(t, keys)
		})

		t.Run("使える鍵が無い本文は 1 回だけ計上する", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(
				rejectedBodyClient(t, []byte(`{"keys":[]}`)), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil,
			)

			keys, err := r.fetch(t.Context())
			require.ErrorIs(t, err, errJWKSNoKeys)
			assert.Nil(t, keys)
		})

		t.Run("kid が重複する本文は 1 回だけ計上する", func(t *testing.T) {
			t.Parallel()
			pub := &newRSAKey(t).PublicKey
			r := newJWKSResolver(
				rejectedBodyClient(
					t,
					jwksWith2Keys(t, testKID, pub, testKID, pub),
				),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				newFakeClock(fixedNow),
				nil,
			)

			keys, err := r.fetch(t.Context())
			require.ErrorIs(t, err, errJWKSDuplicateKID)
			assert.Nil(t, keys)
		})

		t.Run("URL を解決できない場合は取得も計上もせず原因を返す", func(t *testing.T) {
			t.Parallel()
			client := mock_httpclient.NewMockClient(gomock.NewController(t))
			urlFn := func(context.Context) (string, error) { return "", errBoom }
			r := newJWKSResolver(client, urlFn, time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			_, err := r.fetch(t.Context())
			require.ErrorIs(t, err, errBoom)
		})
	})
}

func Test_parseJWKSKeys(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("kid 付き JWKS を kid→公開鍵へパースできる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			keys, err := parseJWKSKeys(jwksPublicJSON(t, &key.PublicKey), testAllowedAlgs)
			require.NoError(t, err)
			assert.Contains(t, keys, testKID)
		})

		t.Run("KeyID の無いエントリを含む場合、kid 付き鍵のみ採用される", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			set := jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{
					{Key: &key.PublicKey, KeyID: "", Use: "sig", Algorithm: "RS256"},
					{Key: &key.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
				},
			}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			keys, err := parseJWKSKeys(raw, testAllowedAlgs)
			require.NoError(t, err)
			assert.Len(t, keys, 1)
			assert.Contains(t, keys, testKID)
		})

		t.Run("非 RSA 鍵（EC）を含む場合、RSA 公開鍵のみ採用される", func(t *testing.T) {
			t.Parallel()
			rsaKey := newRSAKey(t)
			ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			set := jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{
					{Key: &ecKey.PublicKey, KeyID: "ec-key", Use: "sig", Algorithm: "ES256"},
					{Key: &rsaKey.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
				},
			}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			keys, err := parseJWKSKeys(raw, testAllowedAlgs)
			require.NoError(t, err)
			assert.Len(t, keys, 1)
			assert.Contains(t, keys, testKID)
			assert.NotContains(t, keys, "ec-key")
		})

		t.Run("暗号化用途（use=enc）の鍵は署名鍵として採用されない", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			set := jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{
					{Key: &key.PublicKey, KeyID: "enc-key", Use: "enc", Algorithm: "RS256"},
					{Key: &key.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
				},
			}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			keys, err := parseJWKSKeys(raw, testAllowedAlgs)
			require.NoError(t, err)
			assert.Len(t, keys, 1)
			assert.Contains(t, keys, testKID)
			assert.NotContains(t, keys, "enc-key")
		})

		t.Run("JWK が宣言する alg が許可外なら採用されない", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			set := jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{
					{Key: &key.PublicKey, KeyID: "ps-key", Use: "sig", Algorithm: "PS256"},
					{Key: &key.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
				},
			}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			keys, err := parseJWKSKeys(raw, testAllowedAlgs)
			require.NoError(t, err)
			assert.Len(t, keys, 1)
			assert.Contains(t, keys, testKID)
			assert.NotContains(t, keys, "ps-key")
		})

		t.Run("use / alg を宣言しない鍵も採用される", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: testKID}}}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			keys, err := parseJWKSKeys(raw, testAllowedAlgs)
			require.NoError(t, err)
			assert.Contains(t, keys, testKID)
		})

		t.Run("暗号化用途の鍵と kid が重なっても、署名用途の鍵は採用される", func(t *testing.T) {
			t.Parallel()
			encKey := newRSAKey(t)
			sigKey := newRSAKey(t)
			set := jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{
					{Key: &encKey.PublicKey, KeyID: testKID, Use: "enc"},
					{Key: &sigKey.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
				},
			}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			keys, err := parseJWKSKeys(raw, testAllowedAlgs)
			require.NoError(t, err)
			assert.Equal(t, map[string]crypto.PublicKey{testKID: &sigKey.PublicKey}, keys)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON が不正な場合は文書ごと利用不能として分類される", func(t *testing.T) {
			t.Parallel()
			_, err := parseJWKSKeys([]byte("{"), testAllowedAlgs)
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.Equal(t, errJWKSMalformed.Error(), err.Error())
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("利用可能な鍵が無い場合は文書ごと利用不能として分類される", func(t *testing.T) {
			t.Parallel()
			_, err := parseJWKSKeys([]byte(`{"keys":[]}`), testAllowedAlgs)
			require.ErrorIs(t, err, errJWKSNoKeys)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("重複する kid を含む場合は文書ごと不採用になる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			set := jose.JSONWebKeySet{
				Keys: []jose.JSONWebKey{
					{Key: &key.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
					{Key: &key.PublicKey, KeyID: testKID, Use: "sig", Algorithm: "RS256"},
				},
			}
			raw, err := json.Marshal(set)
			require.NoError(t, err)

			_, err = parseJWKSKeys(raw, testAllowedAlgs)
			require.ErrorIs(t, err, errJWKSDuplicateKID)
			assert.NotContains(t, err.Error(), testKID)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

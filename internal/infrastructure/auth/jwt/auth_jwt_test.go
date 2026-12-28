package jwt

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
)

const (
	testIssuer   = "https://issuer.example.com"
	testAudience = "my-api"
	testSubject  = "user-123"
)

// fixedNow はテストで exp / nbf クレームの基準に使う固定時刻です。
var fixedNow = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// drainRecorder は、Drain が呼ばれたことを記録する KeyResolver です。
type drainRecorder struct {
	drained bool
}

// newRSAKey はテスト用の RSA 鍵ペアを生成します。
func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

// publicKeyPEM は RSA 公開鍵を PKIX 形式の PEM 文字列に変換します。
func publicKeyPEM(t *testing.T, pub *rsa.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// validClaims は固定時刻を基準にした検証を通過する標準クレームを返します。
func validClaims() jwtlib.MapClaims {
	return jwtlib.MapClaims{
		"iss": testIssuer,
		"aud": testAudience,
		"sub": testSubject,
		"exp": jwtlib.NewNumericDate(fixedNow.Add(time.Hour)),
		"nbf": jwtlib.NewNumericDate(fixedNow.Add(-time.Hour)),
	}
}

// signToken は指定した署名方式・typ・クレームでトークン文字列を組み立てます。
func signToken(t *testing.T, key *rsa.PrivateKey, method jwtlib.SigningMethod, typ string, claims jwtlib.MapClaims) string {
	t.Helper()
	token := jwtlib.NewWithClaims(method, claims)
	if typ != "" {
		token.Header["typ"] = typ
	}

	var (
		signed string
		err    error
	)
	switch method {
	case jwtlib.SigningMethodNone:
		signed, err = token.SignedString(jwtlib.UnsafeAllowNoneSignatureType)
	case jwtlib.SigningMethodHS256:
		signed, err = token.SignedString([]byte("shared-secret"))
	default:
		signed, err = token.SignedString(key)
	}
	require.NoError(t, err)
	return signed
}

// newCredential はトークン文字列から Credential を生成します。
func newCredential(t *testing.T, token string) *authbd.Credential {
	t.Helper()
	cred, err := authbd.NewCredential(authbd.SchemeBearer, token)
	require.NoError(t, err)
	return cred
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("妥当なパラメータで生成した Authenticator は正当なトークンを検証できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a, err := New(Params{
				PublicKeyPEM: publicKeyPEM(t, &key.PublicKey),
				Issuer:       testIssuer,
				Audience:     testAudience,
				Clock:        testkit.NewMockClock(t, fixedNow),
			})
			require.NoError(t, err)

			token := signToken(t, key, jwtlib.SigningMethodRS256, "", validClaims())
			authn, err := a.Authenticate(context.Background(), newCredential(t, token))
			require.NoError(t, err)
			assert.Equal(t, testSubject, authn.Subject())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開鍵 PEM が不正な場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := New(Params{
				PublicKeyPEM: "not-a-pem",
				Issuer:       testIssuer,
				Audience:     testAudience,
				Clock:        testkit.NewMockClock(t, fixedNow),
			})
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidPublicKey)
		})

		t.Run("clock が nil の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a, err := New(Params{
				PublicKeyPEM: publicKeyPEM(t, &key.PublicKey),
				Issuer:       testIssuer,
				Audience:     testAudience,
				Clock:        nil,
			})
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("issuer が空の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a, err := New(Params{
				PublicKeyPEM: publicKeyPEM(t, &key.PublicKey),
				Issuer:       "",
				Audience:     testAudience,
				Clock:        testkit.NewMockClock(t, fixedNow),
			})
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("audience が空の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a, err := New(Params{
				PublicKeyPEM: publicKeyPEM(t, &key.PublicKey),
				Issuer:       testIssuer,
				Audience:     "",
				Clock:        testkit.NewMockClock(t, fixedNow),
			})
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})
	})
}

func TestNewWithKeyResolver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注入した KeyResolver で正当なトークンを検証できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a, err := NewWithKeyResolver(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, fixedKeyResolver{key: &key.PublicKey})
			require.NoError(t, err)

			token := signToken(t, key, jwtlib.SigningMethodRS256, "", validClaims())
			authn, err := a.Authenticate(context.Background(), newCredential(t, token))
			require.NoError(t, err)
			assert.Equal(t, testSubject, authn.Subject())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("KeyResolver が nil の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := NewWithKeyResolver(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, nil)
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})
	})
}

// newKeyResolver は固定のダミー鍵を返す KeyResolver です（buildAuthenticator 検証用）。
func newKeyResolver() KeyResolver {
	return fixedKeyResolver{key: "dummy-key"}
}

func Test_buildJWKSURLProvider(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JWKSURL を明示した場合は静的にその URL を返す", func(t *testing.T) {
			t.Parallel()
			fn, err := buildJWKSURLProvider(JWKSParams{JWKSURL: "https://idp.example.test/keys.json"}, stubJWKSClient(t, nil))
			require.NoError(t, err)

			got, err := fn(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "https://idp.example.test/keys.json", got)
		})

		t.Run("JWKSURL 未指定なら issuer からの discovery で jwks_uri を返す", func(t *testing.T) {
			t.Parallel()
			client := jwksClientReturning(t, discoveryDoc(t, testIssuer, testIssuer+"/keys.json"))
			fn, err := buildJWKSURLProvider(JWKSParams{
				Issuer: testIssuer, Clock: testkit.NewMockClock(t, fixedNow),
			}, client)
			require.NoError(t, err)

			got, err := fn(context.Background())
			require.NoError(t, err)
			assert.Equal(t, testIssuer+"/keys.json", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JWKSURL と issuer の両方が空なら設定エラーになる", func(t *testing.T) {
			t.Parallel()
			fn, err := buildJWKSURLProvider(JWKSParams{}, stubJWKSClient(t, nil))
			assert.Nil(t, fn)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("override URL が http かつ AllowInsecureURL=false なら設定エラーになる", func(t *testing.T) {
			t.Parallel()
			fn, err := buildJWKSURLProvider(JWKSParams{JWKSURL: "http://idp.example.test/keys.json"}, stubJWKSClient(t, nil))
			assert.Nil(t, fn)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("discovery(issuer=http) かつ AllowInsecureURL=false なら設定エラーになる", func(t *testing.T) {
			t.Parallel()
			fn, err := buildJWKSURLProvider(JWKSParams{
				Issuer: "http://issuer.example.test", Clock: testkit.NewMockClock(t, fixedNow),
			}, stubJWKSClient(t, nil))
			assert.Nil(t, fn)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})
	})
}

func Test_fixedKeyResolver_ResolveKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("kid によらず保持する固定公開鍵を返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := fixedKeyResolver{key: &key.PublicKey}

			got, err := r.ResolveKey(context.Background(), "any-kid")
			require.NoError(t, err)
			assert.Equal(t, &key.PublicKey, got)
		})
	})
}

func Test_buildAuthenticator(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("妥当なパラメータで authenticator を構築し expectedType / issuer を保持する", func(t *testing.T) {
			t.Parallel()
			a, err := buildAuthenticator(Params{
				Issuer:       testIssuer,
				Audience:     testAudience,
				ExpectedType: " at+jwt ",
				Clock:        testkit.NewMockClock(t, fixedNow),
			}, newKeyResolver())
			require.NoError(t, err)

			impl, ok := a.(*authenticator)
			require.True(t, ok)
			assert.Equal(t, "at+jwt", impl.expectedType)
			assert.Equal(t, testIssuer, impl.issuer)
		})

		t.Run("AllowedAlgs / Leeway 未指定でも既定値で構築できる", func(t *testing.T) {
			t.Parallel()
			a, err := buildAuthenticator(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, newKeyResolver())
			require.NoError(t, err)
			assert.NotNil(t, a)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("clock が nil の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := buildAuthenticator(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    nil,
			}, newKeyResolver())
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("issuer が空の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := buildAuthenticator(Params{
				Issuer:   "  ",
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, newKeyResolver())
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("audience が空の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := buildAuthenticator(Params{
				Issuer:   testIssuer,
				Audience: "  ",
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, newKeyResolver())
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})
	})
}

func Test_authenticator_Drain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("鍵解決が待つ対象を持つ場合はその完了待ちへ委譲する", func(t *testing.T) {
			t.Parallel()
			resolver := &drainRecorder{}
			a, err := NewWithKeyResolver(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, resolver)
			require.NoError(t, err)

			d, ok := a.(Drainer)
			require.True(t, ok, "JWT Authenticator は Drainer を満たす")
			require.NoError(t, d.Drain(context.Background()))
			assert.True(t, resolver.drained)
		})

		t.Run("待つ対象を持たない鍵解決では何もしない", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a, err := NewWithKeyResolver(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, fixedKeyResolver{key: &key.PublicKey})
			require.NoError(t, err)

			d, ok := a.(Drainer)
			require.True(t, ok)
			require.NoError(t, d.Drain(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctx がキャンセル済みでも鍵解決の Drain を呼び、キャンセルを返す", func(t *testing.T) {
			t.Parallel()
			resolver := &drainRecorder{}
			a, err := NewWithKeyResolver(Params{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
			}, resolver)
			require.NoError(t, err)
			d, ok := a.(Drainer)
			require.True(t, ok)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			require.ErrorIs(t, d.Drain(ctx), context.Canceled)
			assert.True(t, resolver.drained)
		})
	})
}

// ResolveKey は、テストでは使わないため常にエラーを返します。
func (r *drainRecorder) ResolveKey(context.Context, string) (crypto.PublicKey, error) {
	return nil, errBoom
}

// Drain は、呼ばれたことを記録し、受け取った ctx の Err を返します。
func (r *drainRecorder) Drain(ctx context.Context) error {
	r.drained = true
	return ctx.Err()
}

// signTokenWithTestKID は testKID を kid ヘッダに付けて RS256 で署名したトークン文字列を返します。
func signTokenWithTestKID(t *testing.T, key *rsa.PrivateKey, claims jwtlib.MapClaims) string {
	t.Helper()
	token := jwtlib.NewWithClaims(jwtlib.SigningMethodRS256, claims)
	token.Header["kid"] = testKID

	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

// newJWKSAuthenticator は、JWKS を返すモック httpclient で kid 解決する Authenticator を生成します。
func newJWKSAuthenticator(t *testing.T, jwks []byte) authbd.Authenticator {
	t.Helper()
	a, err := NewJWKS(JWKSParams{
		Issuer:           testIssuer,
		Audience:         testAudience,
		Clock:            testkit.NewMockClock(t, fixedNow),
		JWKSURL:          "http://jwks.example.test/keys.json",
		AllowInsecureURL: true,
	}, stubJWKSClient(t, jwks))
	require.NoError(t, err)
	return a
}

func TestNewJWKS(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JWKS の kid に一致する鍵で署名したトークンを検証できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			a := newJWKSAuthenticator(t, jwksPublicJSON(t, &key.PublicKey))

			token := signTokenWithTestKID(t, key, validClaims())
			authn, err := a.Authenticate(context.Background(), newCredential(t, token))
			require.NoError(t, err)
			assert.Equal(t, testSubject, authn.Subject())
		})

		t.Run("JWKSParams の AllowedAlgs / CacheTTL / UnknownKidCooldown が resolver へ反映される", func(t *testing.T) {
			t.Parallel()
			a, err := NewJWKS(JWKSParams{
				Issuer:             testIssuer,
				Audience:           testAudience,
				AllowedAlgs:        []string{"PS256"},
				Clock:              testkit.NewMockClock(t, fixedNow),
				JWKSURL:            "https://idp.example.test/keys.json",
				CacheTTL:           10 * time.Minute,
				UnknownKidCooldown: 30 * time.Second,
			}, stubJWKSClient(t, nil))
			require.NoError(t, err)

			authn, ok := a.(*authenticator)
			require.True(t, ok)
			r, ok := authn.keyResolver.(*jwksResolver)
			require.True(t, ok)
			assert.Equal(t, []string{"PS256"}, r.allowedAlgs)
			assert.Equal(t, 10*time.Minute, r.cacheTTL)
			assert.Equal(t, 30*time.Second, r.cooldown)
		})

		t.Run("JWKSURL 未指定でも discovery 経由で鍵解決しトークンを検証できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			client := jwksClientReturning(t,
				discoveryDoc(t, testIssuer, testIssuer+"/keys.json"),
				jwksPublicJSON(t, &key.PublicKey),
			)
			a, err := NewJWKS(JWKSParams{
				Issuer: testIssuer, Audience: testAudience, Clock: testkit.NewMockClock(t, fixedNow),
			}, client)
			require.NoError(t, err)

			token := signTokenWithTestKID(t, key, validClaims())
			authn, err := a.Authenticate(context.Background(), newCredential(t, token))
			require.NoError(t, err)
			assert.Equal(t, testSubject, authn.Subject())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JWKS URL と issuer の両方が空の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := NewJWKS(JWKSParams{
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
				JWKSURL:  "",
			}, stubJWKSClient(t, nil))
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("http client が nil の場合は設定エラーになる", func(t *testing.T) {
			t.Parallel()
			a, err := NewJWKS(JWKSParams{
				Issuer:   testIssuer,
				Audience: testAudience,
				Clock:    testkit.NewMockClock(t, fixedNow),
				JWKSURL:  "http://jwks.example.test/keys.json",
			}, nil)
			assert.Nil(t, a)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidParams)
		})

		t.Run("discovery が失敗する場合は無効トークンへ正規化される", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			// discovery 応答の issuer 不一致 → 解決失敗。
			client := newCountingJWKSClient(t, discoveryDoc(t, "https://evil.example.test", testIssuer+"/keys.json"))
			a, err := NewJWKS(JWKSParams{
				Issuer: testIssuer, Audience: testAudience, Clock: testkit.NewMockClock(t, fixedNow),
			}, client)
			require.NoError(t, err)

			token := signTokenWithTestKID(t, key, validClaims())
			_, err = a.Authenticate(context.Background(), newCredential(t, token))
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			assert.Equal(t, 1, client.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, client.rejections())
		})

		t.Run("JWKSの本文が不正な場合は無効トークンにせず利用不能を返す", func(t *testing.T) {
			t.Parallel()
			client := newCountingJWKSClient(t, []byte("{"))
			a, err := NewJWKS(JWKSParams{
				JWKSURL: testIssuer + "/keys.json", Issuer: testIssuer, Audience: testAudience, Clock: testkit.NewMockClock(t, fixedNow),
			}, client)
			require.NoError(t, err)

			_, err = a.Authenticate(t.Context(), newCredential(t, signTokenWithTestKID(t, newRSAKey(t), validClaims())))
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, client.rejections())
		})

		t.Run("kid は一致するが署名鍵が異なるトークンは拒否される", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			otherKey := newRSAKey(t)
			a := newJWKSAuthenticator(t, jwksPublicJSON(t, &key.PublicKey))

			token := signTokenWithTestKID(t, otherKey, validClaims())
			authn, err := a.Authenticate(context.Background(), newCredential(t, token))
			assert.Nil(t, authn)
			require.ErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
		})
	})
}

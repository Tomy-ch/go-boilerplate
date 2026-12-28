package jwt

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	mock_httpclient "go-boilerplate/internal/infrastructure/httpclient/mock"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/pkg/xerrors"
)

const (
	testKID = "mock-key-1"
	// jwksTestURL は resolver テストで使う任意の JWKS エンドポイント URL です（取得はモックで代替）。
	jwksTestURL = "http://jwks.example.test/keys.json"
)

// errBoom は fetch 失敗を模す任意の下流エラーです。
var errBoom = xerrors.New("jwks fetch boom")

// testAllowedAlgs は parseJWKSKeys に渡す許可署名アルゴリズムです。
var testAllowedAlgs = []string{"RS256"}

// fakeClock は手動で時刻を前進できるテスト用の clock.Clock です（TTL / cooldown の境界検証用）。
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

type countingJWKSClient struct {
	*mock_httpclient.MockClient

	mu       sync.Mutex
	calls    int
	rejected []httpclient.Downstream
}

// blockedFetch は、取得を任意の時点まで足止めするモックの制御口です。
// entered は取得に入ったことを、release は取得を完了させてよいことを表します。
type blockedFetch struct {
	entered chan struct{}
	release chan struct{}
}

// refreshResult は、別 goroutine で走らせた refresh の戻り値です。
type refreshResult struct {
	fetched bool
	err     error
}

// jwksPublicJSON は testKID を持つ公開鍵 1 本の JWKS（公開部のみ）の JSON を go-jose で組み立てます。
func jwksPublicJSON(t *testing.T, pub *rsa.PublicKey) []byte {
	t.Helper()
	set := jose.JSONWebKeySet{
		Keys: []jose.JSONWebKey{{Key: pub, KeyID: testKID, Use: "sig", Algorithm: "RS256"}},
	}
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	return raw
}

// signTokenWithTestKID は testKID を kid ヘッダに付けて RS256 で署名したトークン文字列を返します。
// jwksWithKey は、指定 kid の RSA 公開鍵 1 本の JWKS(JSON) を組み立てます。
func jwksWithKey(t *testing.T, kid string, pub *rsa.PublicKey) []byte {
	t.Helper()
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: pub, KeyID: kid, Use: "sig", Algorithm: "RS256"}}}
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	return raw
}

// jwksWith2Keys は、指定 2 kid の RSA 公開鍵を持つ JWKS(JSON) を組み立てます（ローテ後の集合を模す）。
func jwksWith2Keys(t *testing.T, kid1 string, pub1 *rsa.PublicKey, kid2 string, pub2 *rsa.PublicKey) []byte {
	t.Helper()
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: pub1, KeyID: kid1, Use: "sig", Algorithm: "RS256"},
		{Key: pub2, KeyID: kid2, Use: "sig", Algorithm: "RS256"},
	}}
	raw, err := json.Marshal(set)
	require.NoError(t, err)
	return raw
}

// jwksClientReturning は、Do 呼び出しごとに bodies を順に返す httpclient.Client です（末尾以降は最後を繰り返す）。
func jwksClientReturning(t *testing.T, bodies ...[]byte) httpclient.Client {
	t.Helper()
	ctrl := gomock.NewController(t)
	client := mock_httpclient.NewMockClient(ctrl)
	call := 0
	client.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *httpclient.Request) (*httpclient.Response, error) {
			b := bodies[min(call, len(bodies)-1)]
			call++
			return &httpclient.Response{StatusCode: 200, Body: b}, nil
		},
	).AnyTimes()
	return client
}

// newCountingJWKSClient は、bodies を呼び出しごとに順に返します（末尾以降は最後を繰り返す）。
// 取得は別の goroutine で走り、そこでモックが失敗すると試験が止まるため、回数は期待値にせず記録します。
func newCountingJWKSClient(t *testing.T, bodies ...[]byte) *countingJWKSClient {
	t.Helper()
	c := &countingJWKSClient{MockClient: mock_httpclient.NewMockClient(gomock.NewController(t))}
	c.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *httpclient.Request) (*httpclient.Response, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			b := bodies[min(c.calls, len(bodies)-1)]
			c.calls++
			return &httpclient.Response{StatusCode: 200, Body: b}, nil
		},
	).AnyTimes()
	c.EXPECT().RecordInvalidResponse(gomock.Any(), gomock.Any()).Do(
		func(_ context.Context, downstream httpclient.Downstream) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.rejected = append(c.rejected, downstream)
		},
	).AnyTimes()
	return c
}

func (c *countingJWKSClient) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingJWKSClient) rejections() []httpclient.Downstream {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.rejected)
}

func signTokenWithTestKID(t *testing.T, key *rsa.PrivateKey, claims jwtlib.MapClaims) string {
	t.Helper()
	token := jwtlib.NewWithClaims(jwtlib.SigningMethodRS256, claims)
	token.Header["kid"] = testKID

	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

// stubJWKSClient は Do が常に body(JWKS) を返す httpclient.Client のモックです。
func stubJWKSClient(t *testing.T, body []byte) httpclient.Client {
	t.Helper()
	ctrl := gomock.NewController(t)
	client := mock_httpclient.NewMockClient(ctrl)
	client.EXPECT().Do(gomock.Any(), gomock.Any()).
		Return(&httpclient.Response{StatusCode: 200, Body: body}, nil).AnyTimes()
	return client
}

func rejectedBodyClient(t *testing.T, body []byte) httpclient.Client {
	t.Helper()
	client := mock_httpclient.NewMockClient(gomock.NewController(t))
	client.EXPECT().Do(gomock.Any(), gomock.Any()).
		Return(&httpclient.Response{StatusCode: 200, Body: body}, nil).Times(1)
	client.EXPECT().RecordInvalidResponse(gomock.Any(), jwksDownstream).Times(1)
	return client
}

// staticURL は、常に固定 URL を返す jwksResolver 用の URL 供給関数です。
//
//nolint:unparam // テスト用ヘルパ。任意 URL を渡せるよう引数化している
func staticURL(u string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return u, nil }
}

// newJWKSClientDoing は、do の結果を返し、呼び出しの回数を記録します。do は 1 から始まる呼び出しの番号を受け取ります。
func newJWKSClientDoing(
	t *testing.T, do func(ctx context.Context, call int) (*httpclient.Response, error),
) *countingJWKSClient {
	t.Helper()
	c := &countingJWKSClient{MockClient: mock_httpclient.NewMockClient(gomock.NewController(t))}
	c.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *httpclient.Request) (*httpclient.Response, error) {
			c.mu.Lock()
			c.calls++
			call := c.calls
			c.mu.Unlock()
			return do(ctx, call)
		},
	).AnyTimes()
	return c
}

// newBlockedJWKSClient は、release を閉じるか ctx が終わるまで取得を足止めします。
func newBlockedJWKSClient(t *testing.T, pub *rsa.PublicKey, release <-chan struct{}) *countingJWKSClient {
	t.Helper()
	body := jwksPublicJSON(t, pub)
	return newJWKSClientDoing(t, func(ctx context.Context, _ int) (*httpclient.Response, error) {
		select {
		case <-ctx.Done():
			return nil, xerrors.Wrap(apperror.ErrCanceled, "canceled")
		case <-release:
			return &httpclient.Response{StatusCode: 200, Body: body}, nil
		}
	})
}

// newJWKSClientFailingAfterFirst は、1 回目だけ成功し、2 回目からは errBoom を返します。
func newJWKSClientFailingAfterFirst(t *testing.T, pub *rsa.PublicKey) *countingJWKSClient {
	t.Helper()
	body := jwksPublicJSON(t, pub)
	return newJWKSClientDoing(t, func(_ context.Context, call int) (*httpclient.Response, error) {
		if call > 1 {
			return nil, errBoom
		}
		return &httpclient.Response{StatusCode: 200, Body: body}, nil
	})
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

func Test_jwksResolver_ResolveKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("鮮度内キャッシュに kid がある場合、再取得せず解決する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// Times(1): 2 回目の解決は鮮度内キャッシュ命中で Do を呼ばない。
			client.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&httpclient.Response{StatusCode: 200, Body: jwksPublicJSON(t, &key.PublicKey)}, nil).
				Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			k1, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &key.PublicKey, k1)

			k2, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &key.PublicKey, k2)
		})

		t.Run("キャッシュ TTL 経過後は再取得する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// Times(2): TTL 経過で鮮度切れとなり 2 回目は再取得する。
			client.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&httpclient.Response{StatusCode: 200, Body: jwksPublicJSON(t, &key.PublicKey)}, nil).
				Times(2)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)

			_, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)

			clk.advance(time.Hour + time.Minute)
			_, err = r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
		})

		t.Run("鮮度内でも未知 kid は cooldown 経過後に再取得しローテ後の鍵を解決する", func(t *testing.T) {
			t.Parallel()
			keyA := newRSAKey(t)
			keyB := newRSAKey(t)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(
				jwksClientReturning(t, jwksWithKey(t, testKID, &keyA.PublicKey), jwksWithKey(t, "kid-2", &keyB.PublicKey)),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				clk,
				nil,
			)

			kA, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &keyA.PublicKey, kA)

			clk.advance(jwksRefreshCooldown + time.Second)
			kB, err := r.ResolveKey(context.Background(), "kid-2")
			require.NoError(t, err)
			assert.Equal(t, &keyB.PublicKey, kB)
		})

		t.Run("同じ kid の鍵が差し替わった場合、TTL 経過後は新しい鍵を返す", func(t *testing.T) {
			t.Parallel()
			oldKey := newRSAKey(t)
			newKey := newRSAKey(t)
			clk := newFakeClock(fixedNow)
			client := jwksClientReturning(t, jwksPublicJSON(t, &oldKey.PublicKey), jwksPublicJSON(t, &newKey.PublicKey))
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			got, err := r.ResolveKey(t.Context(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &oldKey.PublicKey, got)

			clk.advance(time.Hour)
			got, err = r.ResolveKey(t.Context(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &newKey.PublicKey, got)
		})

		t.Run("鮮度内の再取得が失敗しても、取得済みの kid は解決できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			clk := newFakeClock(fixedNow)
			client := newJWKSClientFailingAfterFirst(t, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			_, err := r.ResolveKey(t.Context(), testKID)
			require.NoError(t, err)

			clk.advance(jwksRefreshCooldown)
			_, err = r.ResolveKey(t.Context(), "unknown-kid")
			require.ErrorIs(t, err, errBoom)

			got, err := r.ResolveKey(t.Context(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &key.PublicKey, got)
			assert.Equal(t, 2, client.count())
		})

		t.Run("先行する取得を待った呼び出し元も、追加の取得なしで鍵を受け取る", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)

			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				client := newBlockedJWKSClient(t, &key.PublicKey, release)
				r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				leading := goRefresh(r, ctx)
				synctest.Wait()
				assert.Equal(t, 1, client.count())

				var got crypto.PublicKey
				waited := make(chan error, 1)
				go func() {
					resolved, err := r.ResolveKey(ctx, testKID)
					got = resolved
					waited <- err
				}()
				synctest.Wait()
				assert.Empty(t, waited, "先行する取得が終わるまで待つ")

				close(release)
				synctest.Wait()
				require.Len(t, leading, 1)
				require.NoError(t, (<-leading).err)
				require.Len(t, waited, 1)
				require.NoError(t, <-waited)
				assert.Equal(t, &key.PublicKey, got)
				assert.Equal(t, 1, client.count())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fetch がエラーの場合、正規化せず原因を素の error として伝播する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			_, err := r.ResolveKey(context.Background(), testKID)
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("cooldown 中の再取得は再fetchせず直近の失敗原因を伝播する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// Times(1): 2 回目は cooldown で throttle され Do を呼ばない（直近エラーを伝播）。
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			_, err1 := r.ResolveKey(context.Background(), testKID)
			require.ErrorIs(t, err1, errBoom)

			_, err2 := r.ResolveKey(context.Background(), testKID)
			require.NotErrorIs(t, err2, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err2, errBoom)
		})

		t.Run("cooldown 経過後は再取得する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// 1 回目は失敗、cooldown 経過後の 2 回目で再取得して回復する。
			firstFetch := client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&httpclient.Response{StatusCode: 200, Body: jwksPublicJSON(t, &key.PublicKey)}, nil).
				Times(1).After(firstFetch)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)

			_, err1 := r.ResolveKey(context.Background(), testKID)
			require.ErrorIs(t, err1, errBoom)

			clk.advance(jwksRefreshCooldown + time.Second)
			k, err2 := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err2)
			assert.Equal(t, &key.PublicKey, k)
		})

		t.Run("再取得に成功しても要求 kid が JWKS に無い場合は拒否する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(
				stubJWKSClient(t, jwksWithKey(t, testKID, &key.PublicKey)),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				newFakeClock(fixedNow),
				nil,
			)

			_, err := r.ResolveKey(context.Background(), "absent-kid")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSNoMatchingKID)
			// 特定 kid の不在は文書が使えないことを意味しないため、利用不能へは分類しない。
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("直近取得が成功なら cooldown 中の未知 kid は再取得せず拒否する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// Times(1): 初回取得のみ。cooldown 中の未知 kid は再取得しない。
			client.EXPECT().Do(gomock.Any(), gomock.Any()).
				Return(&httpclient.Response{StatusCode: 200, Body: jwksWithKey(t, testKID, &key.PublicKey)}, nil).
				Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			_, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			_, err = r.ResolveKey(context.Background(), "unknown-kid")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSNoMatchingKID)
		})

		t.Run("TTL 経過後の再取得が失敗した場合、古い鍵を返さず原因を返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			clk := newFakeClock(fixedNow)
			client := newJWKSClientFailingAfterFirst(t, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			_, err := r.ResolveKey(t.Context(), testKID)
			require.NoError(t, err)

			clk.advance(time.Hour)
			got, err := r.ResolveKey(t.Context(), testKID)
			require.ErrorIs(t, err, errBoom)
			assert.Nil(t, got)

			got, err = r.ResolveKey(t.Context(), testKID)
			require.ErrorIs(t, err, errBoom)
			assert.Nil(t, got, "失敗した再取得で鮮度は延びない")
			assert.Equal(t, 2, client.count())
		})
	})
}

func Test_jwksResolver_negativeCache(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不在確定 kid は cooldown 経過後も再取得せず拒否する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			cc := newCountingJWKSClient(t, jwksWithKey(t, testKID, &key.PublicKey))
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)

			// 初回の未知 kid は 1 度だけ再取得し、不在を確定して negative へ記録する。
			_, err := r.ResolveKey(context.Background(), "absent-kid")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSNoMatchingKID)
			require.Equal(t, 1, cc.count())

			// cooldown を跨いでも、同一の不在確定 kid は再取得しない（negative cache が抑止する）。
			clk.advance(jwksRefreshCooldown + time.Second)
			_, err = r.ResolveKey(context.Background(), "absent-kid")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSKIDKnownAbsent)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, 1, cc.count(), "不在確定 kid は cooldown 経過後も再取得しない")
			assert.Empty(t, cc.rejections())
		})

		t.Run("世代交代（cacheTTL 経過）で negative がクリアされ回転追加の kid を解決する", func(t *testing.T) {
			t.Parallel()
			keyA := newRSAKey(t)
			keyB := newRSAKey(t)
			cc := newCountingJWKSClient(
				t,
				jwksWithKey(t, testKID, &keyA.PublicKey),
				jwksWithKey(t, "kid-2", &keyB.PublicKey),
			)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)

			// 現世代 {testKID} で kid-2 は不在確定（negative 記録）。
			_, err := r.ResolveKey(context.Background(), "kid-2")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSNoMatchingKID)
			require.Equal(t, 1, cc.count())

			// cacheTTL 経過で世代が失効 → 再取得で鍵集合が変わり negative はクリアされ kid-2 を解決する。
			clk.advance(time.Hour + time.Minute)
			kB, err := r.ResolveKey(context.Background(), "kid-2")
			require.NoError(t, err)
			assert.Equal(t, &keyB.PublicKey, kB)
			assert.Equal(t, 2, cc.count())
			assert.Empty(t, cc.rejections())
		})

		t.Run("cooldown 中に問い合わせた kid は negative 記録されず、cooldown 明けの再取得で回転追加を解決する", func(t *testing.T) {
			t.Parallel()
			keyA := newRSAKey(t)
			keyB := newRSAKey(t)
			cc := newCountingJWKSClient(
				t,
				jwksWithKey(t, testKID, &keyA.PublicKey),
				jwksWith2Keys(t, testKID, &keyA.PublicKey, "kid-2", &keyB.PublicKey),
			)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)

			// 初回取得で {testKID} をキャッシュ。
			_, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			require.Equal(t, 1, cc.count())

			// cooldown 中に未知 kid-2 を問い合わせる → throttle で未取得。不在確定として記録してはならない。
			clk.advance(jwksRefreshCooldown / 2)
			_, err = r.ResolveKey(context.Background(), "kid-2")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSNoMatchingKID)
			require.Equal(t, 1, cc.count(), "cooldown 中は再取得しない")

			// cooldown 明け（provider が kid-2 を追加）→ 再取得して kid-2 を解決できる（取りこぼさない）。
			clk.advance(jwksRefreshCooldown)
			kB, err := r.ResolveKey(context.Background(), "kid-2")
			require.NoError(t, err, "cooldown 中の問い合わせで negative に閉じ込められない")
			assert.Equal(t, &keyB.PublicKey, kB)
			assert.Equal(t, 2, cc.count())
			assert.Empty(t, cc.rejections())
		})

		t.Run("鍵集合が変わらない再取得では negative を保持し bogus kid を再取得しない", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			cc := newCountingJWKSClient(t, jwksWithKey(t, testKID, &key.PublicKey))
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)

			// 初回取得で bogus kid の不在を確定（negative 記録）。
			_, err := r.ResolveKey(context.Background(), "bogus")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSNoMatchingKID)
			require.Equal(t, 1, cc.count())

			// cacheTTL 経過で世代失効 → 同一集合を再取得（negative は破棄されない）。
			clk.advance(time.Hour + time.Minute)
			_, err = r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			require.Equal(t, 2, cc.count(), "TTL 失効で 1 度だけ再取得する")

			// 集合不変のため negative は保持され、bogus kid は再取得を誘発しない。
			_, err = r.ResolveKey(context.Background(), "bogus")
			require.NotErrorIs(t, err, ErrJWTAuthenticatorInvalidToken)
			require.ErrorIs(t, err, errJWKSKIDKnownAbsent)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, 2, cc.count(), "集合不変なら bogus kid の negative を保持し再取得しない")
			assert.Empty(t, cc.rejections())
		})

		t.Run("同時の未知 kid 解決は singleflight + cooldown で fetch を 1 回に抑える", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			cc := newCountingJWKSClient(t, jwksWithKey(t, testKID, &key.PublicKey))
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					_, _ = r.ResolveKey(context.Background(), "unknown-kid")
				})
			}
			wg.Wait()

			assert.Equal(t, 1, cc.count(), "同時の未知 kid 更新は 1 回の fetch に抑制される")
			assert.Empty(t, cc.rejections())
		})
	})
}

func Test_jwksResolver_negativelyCached(t *testing.T) {
	t.Parallel()

	// newFetchedResolver は、fixedNow に取得済みの状態（キャッシュ鮮度内）の resolver と clock を返す。
	newFetchedResolver := func(t *testing.T) (*jwksResolver, *fakeClock) {
		t.Helper()
		clk := newFakeClock(fixedNow)
		r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
		r.fetchedAt = clk.Now()
		return r, clk
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("鮮度内で不在確定済みの kid は true", func(t *testing.T) {
			t.Parallel()

			r, _ := newFetchedResolver(t)
			r.negative = map[string]struct{}{"absent": {}}

			assert.True(t, r.negativelyCached("absent"))
		})

		t.Run("鮮度内でも未記録の kid は false", func(t *testing.T) {
			t.Parallel()

			r, _ := newFetchedResolver(t)
			r.negative = map[string]struct{}{"absent": {}}

			assert.False(t, r.negativelyCached("other"))
		})

		t.Run("未取得（fetchedAt がゼロ）なら false", func(t *testing.T) {
			t.Parallel()

			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			r.negative = map[string]struct{}{"absent": {}}

			assert.False(t, r.negativelyCached("absent"))
		})

		t.Run("cacheTTL 経過後は記録済みでも false（退役後の再評価を許す）", func(t *testing.T) {
			t.Parallel()

			r, clk := newFetchedResolver(t)
			r.negative = map[string]struct{}{"absent": {}}
			clk.advance(time.Hour)

			assert.False(t, r.negativelyCached("absent"))
		})
	})
}

func Test_jwksResolver_recordAbsent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("鮮度内なら不在確定として記録する", func(t *testing.T) {
			t.Parallel()

			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			r.fetchedAt = clk.Now()

			r.recordAbsent("absent")

			assert.Contains(t, r.negative, "absent")
		})

		t.Run("未取得（fetchedAt がゼロ）なら記録しない", func(t *testing.T) {
			t.Parallel()

			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			r.recordAbsent("absent")

			assert.Empty(t, r.negative)
		})

		t.Run("cacheTTL 経過後は記録しない（回転追加された kid を拒否し続けないため）", func(t *testing.T) {
			t.Parallel()

			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			r.fetchedAt = clk.Now()
			clk.advance(time.Hour)

			r.recordAbsent("absent")

			assert.Empty(t, r.negative)
		})
	})
}

func Test_sameKeySet(t *testing.T) {
	t.Parallel()

	keyA := newRSAKey(t)
	keyB := newRSAKey(t)
	base := map[string]crypto.PublicKey{testKID: &keyA.PublicKey, "kid-2": &keyB.PublicKey}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同一 kid 集合は true", func(t *testing.T) {
			t.Parallel()
			other := map[string]crypto.PublicKey{"kid-2": &keyB.PublicKey, testKID: &keyA.PublicKey}
			assert.True(t, sameKeySet(base, other))
		})

		t.Run("kid が増減すると false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, sameKeySet(base, map[string]crypto.PublicKey{testKID: &keyA.PublicKey}))
		})

		t.Run("要素数が同じでも kid が異なると false", func(t *testing.T) {
			t.Parallel()
			other := map[string]crypto.PublicKey{testKID: &keyA.PublicKey, "kid-3": &keyB.PublicKey}
			assert.False(t, sameKeySet(base, other))
		})
	})
}

func Test_newJWKSResolver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cacheTTL が正なら指定値をそのまま保持する", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			assert.Equal(t, time.Hour, r.cacheTTL)
		})

		t.Run("cacheTTL が 0 以下なら既定 TTL が適用される", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), 0, nil, 0, newFakeClock(fixedNow), nil)
			assert.Equal(t, defaultJWKSCacheTTL, r.cacheTTL)
		})

		t.Run("cooldown が 0 以下なら既定 cooldown が適用される", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			assert.Equal(t, jwksRefreshCooldown, r.cooldown)
		})

		t.Run("allowedAlgs が空なら既定の許可アルゴリズムが適用される", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			assert.Equal(t, defaultAllowedAlgs, r.allowedAlgs)
		})
	})
}

func Test_jwksResolver_lookup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("鮮度内キャッシュに kid があれば対応する鍵を返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			r.keys = map[string]crypto.PublicKey{testKID: &key.PublicKey}
			r.fetchedAt = fixedNow

			assert.Equal(t, &key.PublicKey, r.lookup(testKID))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一度も取得していない（fetchedAt がゼロ値）場合は nil を返す", func(t *testing.T) {
			t.Parallel()
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			assert.Nil(t, r.lookup(testKID))
		})

		t.Run("TTL を超過して鮮度切れの場合は nil を返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			r.keys = map[string]crypto.PublicKey{testKID: &key.PublicKey}
			r.fetchedAt = fixedNow
			clk.advance(time.Hour + time.Minute)

			assert.Nil(t, r.lookup(testKID))
		})

		t.Run("鮮度内でも未知の kid は nil を返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)
			r.keys = map[string]crypto.PublicKey{testKID: &key.PublicKey}
			r.fetchedAt = fixedNow

			assert.Nil(t, r.lookup("unknown-kid"))
		})

		t.Run("TTL ちょうどで鮮度切れになり nil を返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(stubJWKSClient(t, nil), staticURL(jwksTestURL), time.Hour, nil, 0, clk, nil)
			r.keys = map[string]crypto.PublicKey{testKID: &key.PublicKey}
			r.fetchedAt = fixedNow
			clk.advance(time.Hour)

			assert.Nil(t, r.lookup(testKID))
		})
	})
}

func Test_jwksResolver_refresh(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得成功時は keys / fetchedAt を更新する", func(t *testing.T) {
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

			fetched, err := r.refresh(context.Background())
			require.NoError(t, err)
			assert.True(t, fetched)
			assert.Equal(t, fixedNow, r.fetchedAt)
			assert.Contains(t, r.keys, testKID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得失敗時は原因を返し lastErr へ保持する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			_, err := r.refresh(context.Background())
			require.ErrorIs(t, err, errBoom)
			assert.True(t, r.fetchedAt.IsZero())
		})

		t.Run("cooldown 中の再取得は再fetchせず直近の失敗原因を伝播する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// Times(1): 2 回目は cooldown で throttle され Do を呼ばない。
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			fetched1, err1 := r.refresh(context.Background())
			require.ErrorIs(t, err1, errBoom)
			assert.True(t, fetched1, "初回は実 fetch する")
			fetched2, err2 := r.refresh(context.Background())
			require.ErrorIs(t, err2, errBoom)
			assert.False(t, fetched2, "cooldown 中は throttle され fetch しない")
		})

		t.Run("本文が不正な取得も cooldown を起動し、明けるまで再取得も計上もしない", func(t *testing.T) {
			t.Parallel()
			cc := newCountingJWKSClient(t, []byte("{"))
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, time.Minute, clk, nil)

			fetched, err := r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.True(t, fetched)
			assert.Equal(t, 1, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, cc.rejections())

			clk.advance(time.Minute - time.Nanosecond)
			fetched, err = r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.False(t, fetched)
			assert.Equal(t, 1, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, cc.rejections())

			clk.advance(time.Nanosecond)
			fetched, err = r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.True(t, fetched)
			assert.Equal(t, 2, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream, jwksDownstream}, cc.rejections())
		})

		t.Run("呼び出し元が離脱した後に届いた本文が不正でも、1 回だけ計上し cooldown が起動する", func(t *testing.T) {
			t.Parallel()
			cc := newCountingJWKSClient(t, []byte("{"))
			entered, release := make(chan struct{}, 2), make(chan struct{})
			urlFn := func(ctx context.Context) (string, error) {
				entered <- struct{}{}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-release:
					return jwksTestURL, nil
				}
			}
			r := newJWKSResolver(cc, urlFn, time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(t.Context())
			left := goRefresh(r, ctx)
			<-entered
			cancel()
			leftResult := <-left
			close(release)
			require.ErrorIs(t, leftResult.err, apperror.ErrCanceled)

			fetched, err := r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.False(t, fetched)
			assert.Equal(t, 1, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, cc.rejections())
		})

		t.Run("呼び出し元がキャンセルで離脱しても取得は完走し cooldown が起動する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()

			leftResult := <-left
			assert.False(t, leftResult.fetched, "離脱は未取得扱い（negative へ載せない）")
			require.ErrorIs(t, leftResult.err, apperror.ErrCanceled)

			close(blocked.release)
			fetched, err := r.refresh(context.Background())
			require.NoError(t, err)
			assert.False(t, fetched, "離脱した取得が cooldown を起動しているため再取得しない")
		})

		t.Run("離脱した取得の結果は他の呼び出し元が追加取得なしで使える", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()
			<-left
			close(blocked.release)

			got, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &key.PublicKey, got)
		})

		t.Run("先行取得の完了を待つ側も自分の予算で離脱できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered

			// 先行取得が走っている間に別の呼び出し元が来る。取得権を待つ間も自分の deadline は効く。
			waiterCtx, waiterCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer waiterCancel()
			fetched, err := r.refresh(waiterCtx)
			assert.False(t, fetched)
			require.ErrorIs(t, err, apperror.ErrUnavailable)

			cancel()
			<-left
			close(blocked.release)
			_, _ = r.refresh(context.Background())
		})

		t.Run("呼び出し元が予算切れで離脱した場合は利用不能として返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err := r.refresh(ctx)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)

			close(blocked.release)
			_, _ = r.refresh(context.Background())
		})
	})
}

func Test_jwksResolver_fetchAndRecord(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得成功を lastAttempt と keys へ記録する", func(t *testing.T) {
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

			require.NoError(t, r.fetchAndRecord(context.Background()))
			assert.Equal(t, fixedNow, r.lastAttempt)
			assert.Equal(t, fixedNow, r.fetchedAt)
			assert.Contains(t, r.keys, testKID)
			require.NoError(t, r.lastErr)
		})

		t.Run("公開鍵集合が変わる取得成功では不在確定を破棄する", func(t *testing.T) {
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
			r.negative = map[string]struct{}{"absent-kid": {}}

			require.NoError(t, r.fetchAndRecord(context.Background()))
			assert.Empty(t, r.negative)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得失敗は lastErr へ記録し鍵の世代は進めない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			require.ErrorIs(t, r.fetchAndRecord(context.Background()), errBoom)
			assert.Equal(t, fixedNow, r.lastAttempt, "失敗も試行として記録し cooldown を起動する")
			require.ErrorIs(t, r.lastErr, errBoom)
			assert.True(t, r.fetchedAt.IsZero())
		})
	})
}

func Test_jwksResolver_Drain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("切り離して走っている取得の完了を待つ", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()
			<-left

			close(blocked.release)
			require.NoError(t, r.Drain(context.Background()))
			assert.Equal(t, fixedNow, r.lastAttempt, "待ち終えた時点で取得結果が記録されている")
		})

		t.Run("待つ対象が無ければ即座に返る", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			require.NoError(t, r.Drain(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ちきれずに ctx が終わった場合は利用不能として返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()
			<-left

			drainCtx, drainCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer drainCancel()
			require.ErrorIs(t, r.Drain(drainCtx), apperror.ErrUnavailable)

			close(blocked.release)
			require.NoError(t, r.Drain(context.Background()))
		})
	})
}

func Test_detachedErr(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセルでの離脱はキャンセルとして分類する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := detachedErr(ctx)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("予算切れでの離脱は利用不能として分類する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithDeadline(context.Background(), fixedNow)
			defer cancel()

			err := detachedErr(ctx)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

// newBlockedFetch は、1 回だけ呼ばれ release まで応答しない Do をモックへ仕込みます。
// 実際の httpclient と同じく渡された ctx のキャンセルに反応するため、取得へ何の context が渡ったかが結果に現れます。
func newBlockedFetch(t *testing.T, client *mock_httpclient.MockClient, pub *rsa.PublicKey) blockedFetch {
	t.Helper()
	b := blockedFetch{entered: make(chan struct{}), release: make(chan struct{})}
	body := jwksPublicJSON(t, pub)
	client.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *httpclient.Request) (*httpclient.Response, error) {
			close(b.entered)
			select {
			case <-ctx.Done():
				return nil, xerrors.Wrap(apperror.ErrCanceled, "canceled")
			case <-b.release:
				return &httpclient.Response{StatusCode: 200, Body: body}, nil
			}
		},
	).Times(1)
	return b
}

// goRefresh は refresh を別 goroutine で走らせ、その戻り値を 1 度だけ送ります。
func goRefresh(r *jwksResolver, ctx context.Context) <-chan refreshResult {
	out := make(chan refreshResult, 1)
	go func() {
		fetched, err := r.refresh(ctx)
		out <- refreshResult{fetched: fetched, err: err}
	}()
	return out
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

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

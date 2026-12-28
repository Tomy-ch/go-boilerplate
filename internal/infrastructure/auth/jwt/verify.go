package jwt

import (
	"context"
	"strings"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"go-boilerplate/internal/apperror"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/pkg/xerrors"
)

const (
	// scopeClaim は、OAuth2 標準のスコープクレーム名です（スペース区切りの単一文字列）。
	scopeClaim = "scope"
)

// errUnexpectedSigningMethod は、署名方式が RSA 系（RS* / PS*）でない場合のエラーです。
var errUnexpectedSigningMethod = xerrors.New("unexpected signing method type")

// Authenticate は access token（JWT）を検証し、検証済みの Authn を返します。
// cred が nil の場合は無効トークンとして扱います。
// 検証失敗はすべて ErrJWTAuthenticatorInvalidToken（= apperror.ErrUnauthenticated）へ正規化します。
// 署名鍵を取得できない・ctx が終了した場合は検証の結論を出せていないため正規化せず、
// apperror.ErrCanceled / apperror.ErrUnavailable を運ぶ原因をそのまま返します。
func (a *authenticator) Authenticate(ctx context.Context, cred *authbd.Credential) (*authbd.Authn, error) {
	if cred == nil {
		return nil, xerrors.Wrap(ErrJWTAuthenticatorInvalidToken, "credential is nil")
	}

	claims := jwtlib.MapClaims{}
	token, err := a.parser.ParseWithClaims(cred.Token(), claims, a.keyFunc(ctx))
	if err != nil || !token.Valid {
		if xerrors.Is(err, apperror.ErrCanceled) || xerrors.Is(err, apperror.ErrUnavailable) {
			return nil, err
		}
		return nil, xerrors.Join(ErrJWTAuthenticatorInvalidToken, err)
	}

	if err := a.verifyType(token); err != nil {
		return nil, err
	}

	subject, err := claims.GetSubject()
	if err != nil || strings.TrimSpace(subject) == "" {
		return nil, xerrors.Wrap(ErrJWTAuthenticatorInvalidToken, "subject missing")
	}

	// iss は parser が設定値と照合済みのため、クレームからではなく設定値（前後の空白を除いたもの）を採用する。
	return authbd.New(subject, a.issuer, extractScopes(claims), map[string]any(claims))
}

// keyFunc は、ctx を捕捉した jwtlib.Keyfunc を返します。署名検証に用いる公開鍵を KeyResolver 経由で解決します。
// 解決する鍵は RSA 公開鍵であるため、RSA 系（RS* / PS*）以外の署名方式は
// alg allowlist をすり抜けても鍵種別不一致として拒否します（鍵混同の防御）。
func (a *authenticator) keyFunc(ctx context.Context) jwtlib.Keyfunc {
	return func(token *jwtlib.Token) (any, error) {
		switch token.Method.(type) {
		case *jwtlib.SigningMethodRSA, *jwtlib.SigningMethodRSAPSS:
			kid, _ := token.Header["kid"].(string)
			return a.keyResolver.ResolveKey(ctx, kid)
		default:
			return nil, errUnexpectedSigningMethod
		}
	}
}

// verifyType は expectedType が設定されている場合に typ ヘッダを検証し、ID Token 等の誤用を拒否します。
func (a *authenticator) verifyType(token *jwtlib.Token) error {
	if a.expectedType == "" {
		return nil
	}
	typ, _ := token.Header["typ"].(string)
	if !strings.EqualFold(typ, a.expectedType) {
		return xerrors.Wrap(ErrJWTAuthenticatorInvalidToken, "unexpected token type")
	}
	return nil
}

// extractScopes は OAuth2 標準 scope クレーム（スペース区切り文字列）を []string に分割します。
// scope クレームが無い場合と文字列型でない場合は nil を、空か空白だけの場合は空のスライスを返します。
func extractScopes(claims jwtlib.MapClaims) []string {
	raw, ok := claims[scopeClaim].(string)
	if !ok {
		return nil
	}
	return strings.Fields(raw)
}

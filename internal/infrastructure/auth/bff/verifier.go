// Package bff は、ローカルの BFF サービス資格情報を検証します。
package bff

import (
	"context"
	"crypto/rsa"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/pkg/xerrors"

	jwt "github.com/golang-jwt/jwt/v5"
)

const (
	// Issuer は、ローカル BFF 資格情報に要求する発行者です。
	Issuer = "urn:gbp:local:njbp"
	// Subject は、許可するローカル BFF の主体です。
	Subject = "njbp"
	// Audience は、ローカル BFF 資格情報に要求する対象サービスです。
	Audience    = "urn:gbp:local:sign-in"
	maxLifetime = time.Minute
)

var errInvalidPublicKey = xerrors.New("invalid local BFF RSA public key")

// Verifier は、専用鍵で BFF のサービス資格情報を検証します。
type Verifier struct {
	key    *rsa.PublicKey
	parser *jwt.Parser
}

// New は、PEM 形式の RSA 公開鍵から検証器を作ります。2048 ビット未満の鍵は拒否します。
func New(publicKey []byte, clk clock.Clock) (*Verifier, error) {
	key, err := jwt.ParseRSAPublicKeyFromPEM(publicKey)
	if err != nil || key.N.BitLen() < 2048 {
		return nil, errInvalidPublicKey
	}
	return &Verifier{
		key: key,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
			jwt.WithIssuer(Issuer),
			jwt.WithAudience(Audience),
			jwt.WithSubject(Subject),
			jwt.WithIssuedAt(),
			jwt.WithExpirationRequired(),
			jwt.WithTimeFunc(clk.Now),
		),
	}, nil
}

// Verify は、サービス JWT を検証して BFF の識別情報を返します。無効な資格情報は ErrUnauthenticated になります。
func (v *Verifier) Verify(_ context.Context, raw string) (signin.Caller, error) {
	var claims jwt.RegisteredClaims
	token, err := v.parser.ParseWithClaims(raw, &claims, func(_ *jwt.Token) (any, error) {
		return v.key, nil
	})
	if err != nil || !token.Valid || claims.IssuedAt == nil || claims.NotBefore == nil {
		return signin.Caller{}, apperror.ErrUnauthenticated
	}
	if !validLifetime(claims) {
		return signin.Caller{}, apperror.ErrUnauthenticated
	}
	return signin.Caller{Issuer: claims.Issuer, Subject: claims.Subject}, nil
}

func validLifetime(claims jwt.RegisteredClaims) bool {
	expires := claims.ExpiresAt.Time
	issued := claims.IssuedAt.Time
	return expires.After(issued) && expires.Sub(issued) <= maxLifetime &&
		!claims.NotBefore.Before(issued) && claims.NotBefore.Before(expires)
}

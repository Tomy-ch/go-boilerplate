//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package registration は、認証済み本人の登録状態を照会します。
package registration

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/pkg/xerrors"
)

const (
	// Eligible は、本人に紐づくアイデンティティが存在せず、登録可能であることを示します。
	Eligible Status = "eligible"
	// Registered は、本人に対応する有効な内部ユーザーが存在することを示します。
	Registered Status = "registered"
	// Unavailable は、本人に対応する内部ユーザーが利用できないことを示します。
	Unavailable Status = "unavailable"
)

// Status は、認証済みの本人の登録状態です。
type Status string

// Usecase は、認証済みの本人の登録状態を照会します。
type Usecase interface {
	// GetStatus は、検証済みの本人の登録状態を返します。本人を特定できない場合は未認証エラーを返します。
	GetStatus(ctx context.Context, principal *auth.Authn) (Status, error)
}

type usecase struct {
	resolver auth.IdentityResolver
	tracer   observability.LayerTracer
}

// New は、resolver を用いて登録状態を照会する Usecase を返します。
func New(resolver auth.IdentityResolver, tf observability.TracerFactory) Usecase {
	return &usecase{resolver: resolver, tracer: tf.Usecase()}
}

func (u *usecase) GetStatus(ctx context.Context, principal *auth.Authn) (Status, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if principal == nil || principal.Issuer() == "" || principal.Subject() == "" {
		return "", apperror.ErrUnauthenticated
	}

	resolved, err := u.resolver.Resolve(ctx, principal)
	if resolved != nil && err != nil {
		return "", xerrors.Wrap(apperror.ErrInternal, "identity resolution returned both a result and an error")
	}
	switch {
	case xerrors.Is(err, auth.ErrIdentityNotFound):
		return Eligible, nil
	case xerrors.Is(err, auth.ErrUserUnavailable):
		return Unavailable, nil
	case xerrors.Is(err, apperror.ErrUnavailable), xerrors.Is(err, apperror.ErrCanceled):
		return "", err
	case err != nil:
		return "", xerrors.Wrap(apperror.ErrInternal, "registration status lookup failed: "+err.Error())
	}

	if resolved == nil || !resolved.HasUserID() ||
		resolved.Issuer() != principal.Issuer() || resolved.Subject() != principal.Subject() {
		return "", xerrors.Wrap(apperror.ErrInternal, "invalid resolved identity for registration status")
	}
	return Registered, nil
}

// Package localsignin は、ローカル試験の認証結果を既存の mock issuer へ接続します。
package localsignin

import (
	"context"
	"crypto/subtle"
	"time"

	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/signin"
)

const (
	fixturePassword  = "local-fixture-only"
	fixtureCode      = "012345"
	expiryFixtureTTL = 10 * time.Second
)

// Provider は、試験用の資格情報から認証完了または追加入力を返します。
type Provider struct {
	issuer *mockIssuer
	clock  clock.Clock
}

// Start は、試験用のログイン ID とパスワードで認証を開始します。
func (p *Provider) Start(ctx context.Context, in signin.Credentials) (signin.Step, error) {
	if subtle.ConstantTimeCompare([]byte(in.Password), []byte(fixturePassword)) != 1 {
		return signin.Step{}, signin.ErrRejected
	}
	switch in.LoginID {
	case "registered@example.test":
		return p.issuer.issue(ctx, "user-john-doe")
	case "unregistered@example.test":
		return p.issuer.issue(ctx, "owner-login-unregistered")
	case "unavailable@example.test":
		return p.issuer.issue(ctx, "user-charlie-davis")
	case "totp@example.test":
		return challenge("registered", time.Time{}), nil
	case "repeat@example.test":
		return challenge("repeat", time.Time{}), nil
	case "expire@example.test":
		return challenge("registered", p.clock.Now().Add(expiryFixtureTTL)), nil
	default:
		return signin.Step{}, signin.ErrRejected
	}
}

// Continue は、現在の追加入力に回答し、次の入力または認証完了を返します。
func (p *Provider) Continue(ctx context.Context, ticket signin.Ticket, code string) (signin.Step, error) {
	if ticket.Kind != signin.TOTP {
		return signin.Step{}, signin.ErrUnsupported
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(fixtureCode)) != 1 {
		return signin.Step{}, signin.ErrRejected
	}
	switch ticket.State {
	case "registered":
		return p.issuer.issue(ctx, "user-john-doe")
	case "repeat":
		return challenge("registered", time.Time{}), nil
	default:
		return signin.Step{}, signin.ErrUnsupported
	}
}

func challenge(state string, deadline time.Time) signin.Step {
	return signin.Step{Ticket: &signin.Ticket{Kind: signin.TOTP, State: state, ExpiresAt: deadline}}
}

//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package signin は、サインインに必要な認証機能の境界を定義します。
package signin

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"
)

// TOTP は、認証アプリの時刻ベースのコードを求める追加入力です。
const TOTP = "totp"

var (
	// ErrRejected は、利用者の資格情報または追加入力が拒否されたことを表します。
	ErrRejected = apperror.WithMeta(apperror.ErrUnauthenticated, apperror.NewMeta("AUTH_REJECTED"))
	// ErrExpired は、試行または継続値を利用できないことを表します。
	ErrExpired = apperror.WithMeta(xerrors.Wrap(apperror.ErrGone, "sign-in attempt expired"), apperror.NewMeta("AUTH_ATTEMPT_EXPIRED"))
	// ErrProvider は、プロバイダーから有効な認証結果を得られない場合のエラーです。
	ErrProvider = apperror.WithMeta(
		xerrors.Wrap(apperror.ErrUnavailable, "sign-in provider unavailable"),
		apperror.NewMeta("AUTH_PROVIDER_UNAVAILABLE"),
	)
	// ErrUnsupported は、返された認証結果や追加入力に対応していない場合のエラーです。
	ErrUnsupported = apperror.WithMeta(
		xerrors.Wrap(apperror.ErrUnavailable, "sign-in provider challenge unsupported"),
		apperror.NewMeta("AUTH_CHALLENGE_UNSUPPORTED"),
	)
)

// Caller は、発行者と主体で認証済み BFF を識別します。
type Caller struct {
	Issuer  string
	Subject string
}

// Credentials は、認証開始に用いるログイン ID とパスワードです。
type Credentials struct {
	LoginID  string
	Password string
}

// Ticket は、追加入力の種別とプロバイダー状態です。期限のゼロ値はプロバイダーが期限を指定しない場合です。
type Ticket struct {
	Kind      string
	State     string
	ExpiresAt time.Time
}

// Token は、検証済みの Access Token とその発行者、主体、有効期限です。
type Token struct {
	Value     string
	Issuer    string
	Subject   string
	ExpiresAt time.Time
}

// Step は、完了時の Token または追加入力時の Ticket のいずれかを持ちます。
type Step struct {
	Token  *Token
	Ticket *Ticket
}

// Provider は、認証開始と追加入力を処理する境界です。
type Provider interface {
	Start(ctx context.Context, credentials Credentials) (Step, error)
	Continue(ctx context.Context, ticket Ticket, code string) (Step, error)
}

// CallerVerifier は、サービス資格情報から認証済み BFF を識別します。
type CallerVerifier interface {
	Verify(ctx context.Context, credential string) (Caller, error)
}

// RateLimitError は、プロバイダーが指定した再試行までの待機時間を保持します。
type RateLimitError struct {
	Delay time.Duration
}

// Error は、試行制限を示す診断文を返します。
func (e *RateLimitError) Error() string { return apperror.ErrTooManyRequests.Error() }

// Unwrap は、このエラーを試行制限として分類します。
func (e *RateLimitError) Unwrap() error { return apperror.ErrTooManyRequests }

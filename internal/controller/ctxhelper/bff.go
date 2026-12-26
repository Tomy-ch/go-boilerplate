package ctxhelper

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/signin"
)

type bffSlotKey struct{}

// WithBFF は、未設定の BFF 呼び出し元スロットを持つコンテキストを返します。
func WithBFF(ctx context.Context) context.Context {
	return context.WithValue(ctx, bffSlotKey{}, &signin.Caller{})
}

// SetBFF は、発行者と主体を既存のスロットに保存します。保存できなければ false を返します。
func SetBFF(ctx context.Context, caller signin.Caller) bool {
	slot, ok := ctx.Value(bffSlotKey{}).(*signin.Caller)
	if !ok || caller.Subject == "" || caller.Issuer == "" {
		return false
	}
	*slot = caller
	return true
}

// RequireBFF は、検証済みの BFF 呼び出し元を返します。未設定なら ErrUnauthenticated を返します。
func RequireBFF(ctx context.Context) (signin.Caller, error) {
	slot, ok := ctx.Value(bffSlotKey{}).(*signin.Caller)
	if !ok || slot.Subject == "" {
		return signin.Caller{}, apperror.ErrUnauthenticated
	}
	return *slot, nil
}

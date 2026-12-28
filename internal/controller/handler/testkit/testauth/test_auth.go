// Package testauth は、テスト用の認証ヘルパーを提供します。
package testauth

import (
	"context"
	"testing"

	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
)

// MakeAvailableAuthn は、テスト用のコンテキストに認証情報を設定します。
// subject が UUID として解釈できる場合は内部 UserID も解決済みにします。
// ゼロ値 UUID の subject は解決できないため、テストを失敗させます。
func MakeAvailableAuthn(ctx context.Context, t *testing.T, subject string) context.Context {
	t.Helper()
	authn, err := auth.New(
		subject,
		auth.IssuerMock,
		[]string{},
		map[string]any{},
	)
	require.NoError(t, err)

	if id, perr := uuid.Parse(subject); perr == nil {
		authn, err = authn.WithUserID(id)
		require.NoError(t, err)
	}

	ctx = ctxhelper.WithAuthn(ctx)
	require.True(t, ctxhelper.SetAuthn(ctx, *authn))
	return ctx
}

// MakeResolvedAuthn は、subject と、それとは別に指定した内部 UserID を持つ認証情報を、コンテキストに設定します。
// subject が空白だけのときと、userID がゼロ値のときは、テストを失敗させます。
func MakeResolvedAuthn(ctx context.Context, t *testing.T, subject string, userID uuid.UUID) context.Context {
	t.Helper()
	authn, err := auth.New(
		subject,
		auth.IssuerMock,
		[]string{},
		map[string]any{},
	)
	require.NoError(t, err)
	resolved, err := authn.WithUserID(userID)
	require.NoError(t, err)

	ctx = ctxhelper.WithAuthn(ctx)
	require.True(t, ctxhelper.SetAuthn(ctx, *resolved))
	return ctx
}

package auth

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/usecase/boundary/signin"

	"github.com/getkin/kin-openapi/openapi3filter"
)

const (
	bffScheme = "BffServiceAuth"
	bffHeader = "X-Bff-Credential"
)

// BFF は、サインイン専用の OpenAPI 認証スキームです。
type BFF struct {
	verifier signin.CallerVerifier
}

// NewBFF は、verifier で BFF 資格情報を検証する認証スキームを返します。
func NewBFF(verifier signin.CallerVerifier) *BFF { return &BFF{verifier: verifier} }

// Scheme は、OpenAPI の BFF 認証スキーム名を返します。
func (b *BFF) Scheme() string { return bffScheme }

// Authenticate は、TLS 上のサインイン 2 操作を認証し、検証済み呼び出し元をコンテキストに格納します。
func (b *BFF) Authenticate(_ context.Context, input *openapi3filter.AuthenticationInput) error {
	req := input.RequestValidationInput.Request
	credentials := req.Header.Values(bffHeader)
	if req.TLS == nil || len(credentials) != 1 || credentials[0] == "" {
		return apperror.ErrUnauthenticated
	}
	if route := input.RequestValidationInput.Route; route == nil || route.Operation == nil ||
		(route.Operation.OperationID != "PostSignIns" && route.Operation.OperationID != "PostSignInChallenges") {
		return apperror.ErrUnauthenticated
	}
	//nolint:contextcheck // OpenAPI が渡す context ではなく、認証結果を保持する元リクエストの context を使う
	caller, err := b.verifier.Verify(req.Context(), credentials[0])
	if err != nil {
		return err
	}
	//nolint:contextcheck // OpenAPI が渡す context ではなく、元リクエストのスロットに書き込む
	if !ctxhelper.SetBFF(req.Context(), caller) {
		return apperror.ErrUnauthenticated
	}
	return nil
}

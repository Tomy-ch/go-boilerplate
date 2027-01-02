//go:generate oapi-codegen --include-tags=v1/coupons/bulk-issue --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/coupons/bulk-issue --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package couponsbulkissue は、/v1/coupons/bulk-issue エンドポイントに関連するハンドラを提供します。
package couponsbulkissue

import (
	"context"
	"net/http"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/controller/conv"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/coupons/bulkissue/gen"
	idempotencymw "go-boilerplate/internal/controller/httpstack/idempotency"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	couponuc "go-boilerplate/internal/usecase/coupon"
	"go-boilerplate/internal/usecase/idempotency"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
)

type server struct {
	uc   couponuc.Usecase
	idem idempotency.Deps
}

// BindHandler は、販促クーポン一括発行のハンドラを Echo に登録します。
func BindHandler(
	e *echo.Echo,
	tf observability.TracerFactory,
	uc couponuc.Usecase,
	idem idempotency.Deps,
) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{
		uc:   uc,
		idem: idem,
	}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
		idempotencymw.StrictMiddleware[gen.StrictHandlerFunc](),
	}))
}

// PostCouponsBulkIssue は、退会していないすべての利用者へ販促クーポンを一括発行します。
func (s *server) PostCouponsBulkIssue(
	ctx context.Context, request gen.PostCouponsBulkIssueRequestObject,
) (gen.PostCouponsBulkIssueResponseObject, error) {
	authn, err := ctxhelper.RequireAuthn(ctx)
	if err != nil {
		return nil, err
	}

	params, err := toIssuePromotionalCouponsParams(request.Body)
	if err != nil {
		return nil, err
	}

	view, _, err := idempotency.Run(ctx, s.idem, http.StatusOK, func(ctx context.Context) (couponuc.IssuePromotionalCouponsView, error) {
		return s.uc.IssuePromotionalCoupons(ctx, &authn, params)
	})
	if err != nil {
		return nil, err
	}

	return gen.PostCouponsBulkIssue200JSONResponse(toBulkIssueResponse(view)), nil
}

// toIssuePromotionalCouponsParams は、要求本文をユースケース入力の語彙へ写します。
func toIssuePromotionalCouponsParams(
	body *gen.CouponBulkIssuePostRequest,
) (couponuc.IssuePromotionalCouponsParams, error) {
	value, err := decimal.Parse(body.Discount.Value)
	if err != nil {
		return couponuc.IssuePromotionalCouponsParams{}, xerrors.Join(apperror.ErrInvalidArgument, err)
	}

	return couponuc.IssuePromotionalCouponsParams{
		DiscountKind:  string(body.Discount.Kind),
		DiscountValue: value,
		ScopeKind:     string(body.Scope.Kind),
		ScopeTargetID: ptr.Map(body.Scope.TargetId, conv.UUID),
		MaxAmount:     body.Discount.MaxAmount,
		ExpiresAt:     body.ExpiresAt,
	}, nil
}

// toBulkIssueResponse は、ユースケース出力を応答の語彙へ写します。
func toBulkIssueResponse(view couponuc.IssuePromotionalCouponsView) gen.CouponBulkIssueResponse {
	return gen.CouponBulkIssueResponse{
		IssuedAt:          view.IssuedAt,
		ExpiresAt:         view.ExpiresAt,
		RecipientCount:    view.RecipientCount,
		IssuedCouponCount: view.IssuedCouponCount,
	}
}

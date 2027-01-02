//go:generate oapi-codegen --include-tags=v1/products/count --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/products/count --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package productcount は、/v1/products/count エンドポイントに関連するハンドラを提供します。
package productcount

import (
	"context"

	"go-boilerplate/internal/controller/conv"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/products/count/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	productuc "go-boilerplate/internal/usecase/product"
	"go-boilerplate/pkg/ptr"

	"github.com/labstack/echo/v5"
)

type server struct {
	uc productuc.Usecase
}

// BindHandler は、商品検索の一致件数ハンドラを Echo に登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, uc productuc.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{uc: uc}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetProductsCount は、検索条件に一致する公開商品の件数を取得します。
func (s *server) GetProductsCount(
	ctx context.Context, request gen.GetProductsCountRequestObject,
) (gen.GetProductsCountResponseObject, error) {
	categoryCodes, err := conv.Int16sPtr(request.Params.CategoryCodes)
	if err != nil {
		return nil, err
	}

	statusCodes, err := conv.Int16sPtr(request.Params.StatusCodes)
	if err != nil {
		return nil, err
	}

	view, err := s.uc.CountProducts(ctx, ctxhelper.OptionalAuthn(ctx), productuc.CountProductsParams{
		CategoryID:         ptr.Map(request.Params.CategoryId, conv.UUID),
		StatusID:           ptr.Map(request.Params.StatusId, conv.UUID),
		CategoryCodes:      categoryCodes,
		StatusCodes:        statusCodes,
		Keyword:            request.Params.Keyword,
		MinPrice:           request.Params.MinPrice,
		MaxPrice:           request.Params.MaxPrice,
		MinQuantity:        request.Params.MinQuantity,
		MaxQuantity:        request.Params.MaxQuantity,
		Discontinued:       request.Params.Discontinued,
		IncludeUnpublished: ptr.Deref(request.Params.IncludeUnpublished, false),
	})
	if err != nil {
		return nil, err
	}

	return gen.GetProductsCount200JSONResponse(gen.ProductCountResponse{Count: view.Count}), nil
}

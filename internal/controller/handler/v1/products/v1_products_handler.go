//go:generate oapi-codegen --include-tags=v1/products --package=gen --generate=types -o ./gen/type.gen.go ../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/products --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../openapi/openapi.gen.yaml

// Package products は、/v1/products エンドポイントに関連するハンドラを提供します。
package products

import (
	"context"

	"go-boilerplate/internal/controller/conv"
	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/products/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	productuc "go-boilerplate/internal/usecase/product"
	"go-boilerplate/internal/usecase/tools/paging"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
)

const sortPublishedAtAsc = "publishedAt"

type server struct {
	uc productuc.Usecase
}

// BindHandler は、商品一覧のハンドラを Echo に登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, uc productuc.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{
		uc: uc,
	}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetProducts は、商品を cursor ページネーションで取得します。認証は任意です。
// includeUnpublished の指定時のみ未公開を含みます。
func (s *server) GetProducts(ctx context.Context, request gen.GetProductsRequestObject) (gen.GetProductsResponseObject, error) {
	cursor, err := paging.NewCursor(request.Params.After, request.Params.First)
	if err != nil {
		return nil, err
	}

	categoryCodes, err := conv.Int16sPtr(request.Params.CategoryCodes)
	if err != nil {
		return nil, err
	}

	statusCodes, err := conv.Int16sPtr(request.Params.StatusCodes)
	if err != nil {
		return nil, err
	}

	list, err := s.uc.ListProducts(ctx, ctxhelper.OptionalAuthn(ctx), productuc.ListProductsParams{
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
		Cursor:             cursor,
		Ascending:          isAscending(request.Params.Sort),
		IncludeUnpublished: ptr.Deref(request.Params.IncludeUnpublished, false),
	})
	if err != nil {
		return nil, err
	}

	products := make([]gen.ProductResponse, len(list.Items))
	for i, dto := range list.Items {
		res, err := toProductResponse(dto)
		if err != nil {
			return nil, err
		}
		products[i] = res
	}

	return gen.GetProducts200JSONResponse(gen.ProductListResponse{
		Products:   products,
		NextCursor: list.NextCursor,
		HasNext:    list.NextCursor != nil,
	}), nil
}

// isAscending は、sort パラメータを昇順フラグへ変換します。publishedAt のみ昇順、それ以外（既定の -publishedAt / 未指定）は降順です。
func isAscending(sort *gen.GetProductsParamsSort) bool {
	return sort != nil && string(*sort) == sortPublishedAtAsc
}

// toProductResponse は、ユースケースの DTO を HTTP レスポンスへ変換します。
// 在庫数・在庫警告閾値・バージョンが int32 に収まらない場合はエラーを返します。
func toProductResponse(dto productuc.ProductView) (gen.ProductResponse, error) {
	quantity, err := safecast.IntToInt32(dto.Quantity)
	if err != nil {
		return gen.ProductResponse{}, xerrors.Wrap(err, "invalid product quantity")
	}

	threshold, err := safecast.IntPtrToInt32Ptr(dto.StockWarningThreshold)
	if err != nil {
		return gen.ProductResponse{}, xerrors.Wrap(err, "invalid product stock warning threshold")
	}

	version, err := safecast.IntToInt32(dto.Version)
	if err != nil {
		return gen.ProductResponse{}, xerrors.Wrap(err, "invalid product version")
	}

	images, err := toProductImageItems(dto.Images)
	if err != nil {
		return gen.ProductResponse{}, err
	}

	return gen.ProductResponse{
		Id:                    dto.ID.ToPrimitive(),
		Name:                  dto.Name,
		Description:           dto.Description,
		Price:                 dto.Price.String(),
		Quantity:              quantity,
		StockWarningThreshold: threshold,
		Status: gen.ProductStatusRef{
			Id:   dto.StatusID.ToPrimitive(),
			Name: dto.StatusName,
		},
		Category: gen.ProductCategoryRef{
			Id:   dto.CategoryID.ToPrimitive(),
			Name: dto.CategoryName,
		},
		PublishedAt:    dto.PublishedAt,
		DiscontinuedAt: dto.DiscontinuedAt,
		Images:         images,
		Version:        version,
	}, nil
}

// toProductImageItems は、商品画像の DTO を HTTP レスポンスへ変換します。
// 表示順が int32 に収まらない場合はエラーを返します。
func toProductImageItems(dtos []productuc.ProductImageItemView) ([]gen.ProductImageItem, error) {
	items := make([]gen.ProductImageItem, len(dtos))
	for i, dto := range dtos {
		displaySort, err := safecast.IntToInt32(dto.DisplaySort)
		if err != nil {
			return nil, xerrors.Wrap(err, "invalid product image display sort")
		}
		items[i] = gen.ProductImageItem{ImagePath: dto.Path, DisplaySort: displaySort}
	}
	return items, nil
}

// toProductImageParams は、HTTP リクエストの商品画像をユースケースの入力へ変換します。
func toProductImageParams(inputs []gen.ProductImageInput) []productuc.ProductImageParams {
	params := make([]productuc.ProductImageParams, len(inputs))
	for i, in := range inputs {
		params[i] = productuc.ProductImageParams{ImagePath: in.ImagePath, DisplaySort: int(in.DisplaySort)}
	}
	return params
}

//go:generate oapi-codegen --include-tags=v1/products/statuses --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/products/statuses --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package productstatuses は、/v1/products/statuses エンドポイントに関連するハンドラを提供します。
package productstatuses

import (
	"context"

	"go-boilerplate/internal/controller/handler/v1/products/statuses/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	statusuc "go-boilerplate/internal/usecase/product/status"

	"github.com/labstack/echo/v5"
)

type server struct {
	uc statusuc.Usecase
}

// BindHandler は、商品ステータスマスタ一覧のハンドラを Echo に登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, uc statusuc.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{
		uc: uc,
	}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetProductStatuses は、商品ステータスマスタの全件をマスタの表示順で返します。表示順の値は応答に含めません。
func (s *server) GetProductStatuses(
	ctx context.Context, _ gen.GetProductStatusesRequestObject,
) (gen.GetProductStatusesResponseObject, error) {
	list, err := s.uc.ListStatuses(ctx)
	if err != nil {
		return nil, err
	}

	productStatuses := make([]gen.ProductStatusResponse, len(list))
	for i, dto := range list {
		productStatuses[i] = toProductStatusResponse(dto)
	}

	return gen.GetProductStatuses200JSONResponse(productStatuses), nil
}

// toProductStatusResponse は、ユースケースの DTO を HTTP レスポンスへ変換します。
func toProductStatusResponse(dto statusuc.StatusDTO) gen.ProductStatusResponse {
	return gen.ProductStatusResponse{
		Id:   dto.ID.ToPrimitive(),
		Code: dto.Code,
		Name: dto.Name,
	}
}

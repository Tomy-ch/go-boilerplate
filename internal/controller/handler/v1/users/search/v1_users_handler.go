//go:generate oapi-codegen --include-tags=v1/users/search --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/users/search --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package search は、/v1/users/search エンドポイントに関連するハンドラを提供します。
package search

import (
	"context"

	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/users/search/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/tools/paging"
	search "go-boilerplate/internal/usecase/user/search"

	"github.com/labstack/echo/v5"
	"github.com/oapi-codegen/runtime/types"
)

type server struct {
	uc search.Usecase
}

// BindHandler は、ユーザー検索エンドポイントのハンドラーをEchoに登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, us search.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{
		uc: us,
	}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetUsersSearch は、検索条件に基づいてユーザーの一覧を取得します。
func (s *server) GetUsersSearch(ctx context.Context, request gen.GetUsersSearchRequestObject) (gen.GetUsersSearchResponseObject, error) {
	authn, err := ctxhelper.RequireAuthn(ctx)
	if err != nil {
		return nil, err
	}

	page, err := paging.NewPageFrom1Based(request.Params.Page, request.Params.PerPage)
	if err != nil {
		return nil, err
	}

	filter := &search.SearchParams{
		Keyword: request.Params.Keyword,
		Active:  request.Params.Active,
	}
	list, err := s.uc.ListUsersByKeywordWithTotal(ctx, &authn, filter, page)
	if err != nil {
		return nil, err
	}

	users := make([]gen.UsersSearchResponseItem, len(list.Items))
	for i, dto := range list.Items {
		users[i] = gen.UsersSearchResponseItem{
			Id:           dto.ID.ToPrimitive(),
			FirstName:    dto.FirstName,
			LastName:     dto.LastName,
			Email:        types.Email(dto.Email),
			Phone:        dto.Phone,
			PostalCode:   dto.PostalCode,
			Prefecture:   dto.PrefectureName,
			City:         dto.City,
			Street:       dto.Street,
			Building:     dto.Building,
			RegisteredAt: dto.RegisteredAt,
			DeletedAt:    dto.DeletedAt,
		}
	}

	return gen.GetUsersSearch200JSONResponse(gen.UsersSearchResponse{
		Users:  users,
		Total:  list.Total,
		Limit:  page.Limit(),
		Offset: page.Offset(),
	}), nil
}

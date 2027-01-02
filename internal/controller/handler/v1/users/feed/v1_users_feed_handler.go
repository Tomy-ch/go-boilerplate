//go:generate oapi-codegen --include-tags=v1/users/feed --package=gen --generate=types -o ./gen/type.gen.go ../../../../../../openapi/openapi.gen.yaml
//go:generate oapi-codegen --include-tags=v1/users/feed --package=gen --generate=echo5-server,strict-server -o ./gen/server.gen.go ../../../../../../openapi/openapi.gen.yaml

// Package feed は、/v1/users/feed エンドポイントに関連するハンドラを提供します。
package feed

import (
	"context"

	"go-boilerplate/internal/controller/ctxhelper"
	"go-boilerplate/internal/controller/handler/v1/users/feed/gen"
	observabilitymw "go-boilerplate/internal/controller/httpstack/observability"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/tools/paging"
	"go-boilerplate/internal/usecase/user"

	"github.com/labstack/echo/v5"
	"github.com/oapi-codegen/runtime/types"
)

type server struct {
	uc user.Usecase
}

// BindHandler は、ユーザーフィードのハンドラを Echo に登録します。
func BindHandler(e *echo.Echo, tf observability.TracerFactory, uc user.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{
		uc: uc,
	}, []gen.StrictMiddlewareFunc{
		observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller()),
	}))
}

// GetUsersFeed は、未削除ユーザーを作成日時の降順（cursor ページネーション）で取得します。
func (s *server) GetUsersFeed(ctx context.Context, request gen.GetUsersFeedRequestObject) (gen.GetUsersFeedResponseObject, error) {
	authn, err := ctxhelper.RequireAuthn(ctx)
	if err != nil {
		return nil, err
	}

	cursor, err := paging.NewCursor(request.Params.After, request.Params.First)
	if err != nil {
		return nil, err
	}

	feed, err := s.uc.ListUsersFeed(ctx, &authn, cursor)
	if err != nil {
		return nil, err
	}

	users := make([]gen.UserResponse, len(feed.Items))
	for i, dto := range feed.Items {
		users[i] = toUserResponse(dto)
	}

	res := gen.UsersFeedResponse{
		Users:      users,
		NextCursor: feed.NextCursor,
		HasNext:    feed.NextCursor != nil,
	}

	return gen.GetUsersFeed200JSONResponse(res), nil
}

// toUserResponse は、ユースケースのDTOをHTTPレスポンスへ変換します。
func toUserResponse(dto user.UserView) gen.UserResponse {
	return gen.UserResponse{
		Id:         dto.ID.ToPrimitive(),
		FirstName:  dto.FirstName,
		LastName:   dto.LastName,
		Email:      types.Email(dto.Email),
		Phone:      dto.Phone,
		PostalCode: dto.PostalCode,
		Prefecture: dto.PrefectureName,
		City:       dto.City,
		Street:     dto.Street,
		Building:   dto.Building,
		DeletedAt:  dto.DeletedAt,
	}
}

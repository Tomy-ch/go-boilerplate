// Package prefectures は、ユーザーが参照する都道府県をまとめて引く手順を、ユーザーのユースケースどうしで共有します。
package prefectures

import (
	"context"

	"go-boilerplate/internal/domain/prefecture"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"
)

// MapByUsers は、us が参照する都道府県を 1 回の問い合わせで取得し、ID をキーにして返します。
// 見つからない都道府県はキーに現れません。それをエラーとするかは、呼び出し側が決めます。
func MapByUsers(
	ctx context.Context, tracer observability.LayerTracer, repo prefecture.Repository, us user.Users,
) (map[uuid.UUID]*prefecture.Prefecture, error) {
	_, byID, err := observability.RunWithSpan(
		ctx, tracer, "usecase", "user", "prefectureMap", func(ctx context.Context) (map[uuid.UUID]*prefecture.Prefecture, error) {
			ids := make([]uuid.UUID, len(us))
			for i, u := range us {
				ids[i] = u.PrefectureID()
			}

			ps, err := repo.FindByIDs(ctx, ids)
			if err != nil {
				return nil, err
			}

			byID := make(map[uuid.UUID]*prefecture.Prefecture, len(ps))
			for _, p := range ps {
				byID[p.ID()] = p
			}

			return byID, nil
		},
	)
	return byID, err
}

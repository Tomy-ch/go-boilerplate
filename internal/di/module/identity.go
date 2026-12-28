package module

import (
	useridentity "go-boilerplate/internal/infrastructure/rdb/repository/useridentity"

	"go.uber.org/fx"
)

// identityModule は、外部アイデンティティの結び付け（IdentityRegistrar）と逆引き（SubjectFinder）を提供する
// fx.Module です。IdentityResolver は含みません（配線先の違いは internal/infrastructure/auth/README.md）。
func identityModule() fx.Option {
	return fx.Module("identity",
		fx.Provide(
			useridentity.NewRegistrar,
			useridentity.NewSubjectFinder,
		),
	)
}

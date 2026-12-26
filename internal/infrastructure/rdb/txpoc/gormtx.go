package txpoc

import (
	"context"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type gormKey struct{}

// GormConfig は、GORM が自分で tx も savepoint も開かない設定を、呼び出しごとに新しい値で返します。
func GormConfig() *gorm.Config {
	return &gorm.Config{
		SkipDefaultTransaction:   true,
		DisableNestedTransaction: true,
		TranslateError:           false,
		PrepareStmt:              false,
		Logger:                   logger.Default.LogMode(logger.Silent),
	}
}

// OpenGorm は、conn だけを使う *gorm.DB を開きます。cfg は GORM が書き換えるので、呼び出しごとに新しい値を渡します。
func OpenGorm(conn gorm.ConnPool, cfg *gorm.Config) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), cfg)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to open gorm")
	}
	return db, nil
}

// GormFromContext は、Do が fn に渡す ctx から、その試行の tx に束縛した *gorm.DB を ctx 付きで取り出します。
func GormFromContext(ctx context.Context) (*gorm.DB, bool) {
	db, ok := ctx.Value(gormKey{}).(*gorm.DB)
	if !ok {
		return nil, false
	}
	return db.WithContext(ctx), true
}

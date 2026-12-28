package driver

import (
	"context"
	"database/sql"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Gorm は、ctx に tx があればその tx で、無ければ db の pool の接続で文を実行する *gorm.DB を返します。
// 終わった tx の ctx を渡すと、文は pool へ戻らず失敗します。エラーは sql.ErrTxDone で、ctx も終わっていれば ctx のエラーです。
func Gorm(ctx context.Context, db DatabaseDriver) *gorm.DB {
	g := db.GormDB().WithContext(ctx)
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		g.Statement.ConnPool = tx
	}
	return g
}

// openGorm は、conn に結んだ *gorm.DB を、接続を使わずに開きます。
// GORM 側の SQL ログは無効にします。理由は README の GORM の節を参照。
func openGorm(conn gorm.ConnPool) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{
		SkipDefaultTransaction:   true,
		DisableNestedTransaction: true,
		DisableAutomaticPing:     true,
		Logger:                   logger.Discard,
	})
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to open gorm")
	}
	return db, nil
}

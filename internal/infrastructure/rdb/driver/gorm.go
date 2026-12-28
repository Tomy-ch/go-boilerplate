package driver

import (
	"context"
	"database/sql"
	"database/sql/driver"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const contextErrorCallback = "driver:keep_context_error"

// GormPool は、pool に結んだ共有の *gorm.DB を持ちます。tx に従わない *gorm.DB を DAO が使わないように、中身は [Gorm] だけが取り出せます。
type GormPool struct {
	db *gorm.DB
}

// Gorm は、ctx に tx があればその tx で、無ければ db の pool の接続で文を実行する *gorm.DB を返します。
// 終わった tx の ctx を渡すと、文は pool へ戻らず失敗します。エラーは sql.ErrTxDone で、ctx も終わっていれば ctx のエラーです。
func Gorm(ctx context.Context, db DatabaseDriver) *gorm.DB {
	g := db.GormPool().db.WithContext(ctx)
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		g.Statement.ConnPool = tx
	}
	return g
}

// openGorm は、conn に結んだ GormPool を、接続を使わずに開きます。
// GORM 側の SQL ログは無効にします。理由は README の GORM の節を参照。
func openGorm(conn gorm.ConnPool) (GormPool, error) {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{
		SkipDefaultTransaction:   true,
		DisableNestedTransaction: true,
		DisableAutomaticPing:     true,
		Logger:                   logger.Discard,
	})
	if err != nil {
		return GormPool{}, xerrors.Wrap(err, "failed to open gorm")
	}
	callbacks := db.Callback()
	if err := xerrors.Join(
		callbacks.Create().After("*").Register(contextErrorCallback, keepContextError),
		callbacks.Query().After("*").Register(contextErrorCallback, keepContextError),
		callbacks.Update().After("*").Register(contextErrorCallback, keepContextError),
		callbacks.Delete().After("*").Register(contextErrorCallback, keepContextError),
		callbacks.Row().After("*").Register(contextErrorCallback, keepContextError),
		callbacks.Raw().After("*").Register(contextErrorCallback, keepContextError),
	); err != nil {
		return GormPool{}, xerrors.Wrap(err, "failed to register gorm callbacks")
	}
	return GormPool{db: db}, nil
}

// keepContextError は、ctx が終わっていれば、driver.ErrBadConn に ctx のエラーを重ねます。
// pgx の stdlib は、ctx が終わって送れなかった文のエラーも driver.ErrBadConn に替えるので、そのままでは取り消しと見分けられません。
func keepContextError(db *gorm.DB) {
	if !xerrors.Is(db.Error, driver.ErrBadConn) {
		return
	}
	if err := db.Statement.Context.Err(); err != nil && !xerrors.Is(db.Error, err) {
		db.Error = xerrors.Join(err, db.Error)
	}
}

//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE
package driver

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type txKey struct{}

// DBTX は、トランザクション・コネクションプールの双方に対して SQL を実行できる最小インターフェースです。
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// New は、ctx の Bridge、ctx の pgx.Tx、db の順に選んで返します。
func New(ctx context.Context, db DatabaseDriver) DBTX {
	if b, ok := ctx.Value(bridgeKey{}).(*Bridge); ok {
		return b
	}
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	if ok {
		return tx
	}
	return db
}

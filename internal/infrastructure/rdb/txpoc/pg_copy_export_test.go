package txpoc

import (
	"context"
	"database/sql/driver"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

var (
	errNoBorrowedConn = xerrors.New("no connection is bound to the context")
	errNotPgxConn     = xerrors.New("not a pgx connection")
)

// PGCopyRow は、COPY で送る 1 行です。
type PGCopyRow struct {
	ID    int64
	Stage string
}

// CopyPGRows は、Do が fn に渡した ctx の tx で、rows を copy_samples へ COPY し、書いた行数を返します。
// after を渡すと、COPY が成功した後、接続を返す前に、書いた行数で呼び、そのエラーを返します。
func CopyPGRows(ctx context.Context, rows []PGCopyRow, after func(copied int64) error) (int64, error) {
	var copied int64
	err := withBorrowedConn(ctx, func(c *pgx.Conn) error {
		var err error
		copied, err = c.CopyFrom(ctx, pgx.Identifier{"copy_samples"}, []string{"id", "stage"},
			pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) { return []any{rows[i].ID, rows[i].Stage}, nil }))
		if err != nil || after == nil {
			return err
		}
		return after(copied)
	})
	return copied, err
}

// ReadPGStage は、COPY と同じ借り方をした接続で、copy_samples の 1 行の stage を読みます。
func ReadPGStage(ctx context.Context, id int64) (string, error) {
	var stage string
	err := withBorrowedConn(ctx, func(c *pgx.Conn) error {
		return c.QueryRow(ctx, "SELECT stage FROM copy_samples WHERE id = $1", id).Scan(&stage)
	})
	return stage, err
}

// withBorrowedConn は、tx の接続で use を呼びます。use が最後まで進まないか、driver.ErrBadConn を返したときは、
// 接続を返す前に tx を取り消します。取り消さないと、接続を閉じる処理が、その tx の終わりを待ち続けます。
func withBorrowedConn(ctx context.Context, use func(*pgx.Conn) error) error {
	borrowed, ok := ctx.Value(connKey{}).(txConn)
	if !ok {
		return errNoBorrowedConn
	}
	return borrowed.conn.Raw(func(dc any) (err error) {
		c, ok := dc.(*stdlib.Conn)
		if !ok {
			return errNotPgxConn
		}
		finished := false
		defer func() {
			if !finished || xerrors.Is(err, driver.ErrBadConn) {
				borrowed.cancel()
			}
		}()
		err = use(c.Conn())
		finished = true
		return err
	})
}

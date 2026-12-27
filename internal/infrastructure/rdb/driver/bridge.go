package driver

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"sync/atomic"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

const txStatusIdle = 'I'

var (
	// ErrBridgeEnded は、橋渡しが終わっているか、接続が tx の外にあるために、SQL を送らなかったことを示します。
	ErrBridgeEnded = xerrors.New("bridged transaction has ended")
	// ErrBridgeRowsOpen は、同じ接続に開いたままの行があるために、SQL を送らなかったことを示します。
	ErrBridgeRowsOpen = xerrors.New("bridged connection has open rows")

	errBridgeNotPgx = xerrors.New("bridged connection is not a pgx connection")
)

var _ DBTX = (*Bridge)(nil)

type bridgeKey struct{}

// Bridge は、*sql.Conn で開いた 1 つの tx の接続で、pgx の API を使う文を実行する DBTX です。
// 結果は全部読み切ってから返すので、返した行を読んでいる間も、同じ tx で次の文を実行できます。
type Bridge struct {
	conn     *sql.Conn
	cancelTx context.CancelFunc
	ended    atomic.Bool
}

// NewBridge は、conn で開いている tx の橋渡しを返します。
// cancelTx には、その tx の BeginTx に渡した ctx を取り消す関数を渡します。
func NewBridge(conn *sql.Conn, cancelTx context.CancelFunc) *Bridge {
	return &Bridge{conn: conn, cancelTx: cancelTx}
}

// WithBridge は、New が b を返すようになる ctx を返します。
func WithBridge(ctx context.Context, b *Bridge) context.Context {
	return context.WithValue(ctx, bridgeKey{}, b)
}

// End は、橋渡しを終わらせます。COMMIT か ROLLBACK の前に呼びます。
func (b *Bridge) End() { b.ended.Store(true) }

// Exec は、query を実行し、コマンドタグを返します。
func (b *Bridge) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	var tag pgconn.CommandTag
	err := b.use(func(c *pgx.Conn) error {
		var err error
		tag, err = c.Exec(ctx, query, args...)
		return err
	})
	return tag, err
}

// Query は、query の結果を読み切り、貯めた行を返します。読む途中のエラーは、行を読み終えるか閉じた後の Err で分かります。
func (b *Bridge) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	var rows *bufferedRows
	err := b.use(func(c *pgx.Conn) error {
		src, err := c.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		rows = bufferRows(src)
		return nil
	})
	if err != nil {
		return &bufferedRows{err: err, closed: true}, err
	}
	return rows, nil
}

// QueryRow は、query の先頭の行を返します。後の行を読むときのエラーも、先頭の行の値を入れたうえで Scan が返します。
// *pgtype.DriverBytes へは変換できません。
func (b *Bridge) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, _ := b.Query(ctx, query, args...)
	return &bufferedRow{rows: rows}
}

// use は、panic か Goexit で抜けるときと driver.ErrBadConn を返すときに、先に tx を取り消します。
// Raw はその後に接続を閉じ、閉じる処理は tx の終わりを待つためです。
// run の間は接続のロックを持っているので、引数の変換やトレーサーから同じ tx を使うと、戻りません。
func (b *Bridge) use(run func(*pgx.Conn) error) error {
	return b.conn.Raw(func(dc any) (err error) {
		finished := false
		defer func() {
			if !finished || xerrors.Is(err, sqldriver.ErrBadConn) {
				b.cancelTx()
			}
		}()
		c, err := b.usable(dc)
		if err == nil {
			err = run(c)
		}
		finished = true
		return err
	})
}

// TxStatus はサーバーから受け取った最後の状態なので、COMMIT を始めた tx は、End の印で見分けます。
// pgx は、使用中と分かる前に読みかけの結果を上書きすることがあるので、IsBusy は pgx を呼ぶ前に見ます。
func (b *Bridge) usable(dc any) (*pgx.Conn, error) {
	sc, ok := dc.(*stdlib.Conn)
	if !ok {
		return nil, errBridgeNotPgx
	}
	pc := sc.Conn().PgConn()
	if b.ended.Load() || pc.TxStatus() == txStatusIdle {
		return nil, ErrBridgeEnded
	}
	if pc.IsBusy() {
		return nil, ErrBridgeRowsOpen
	}
	return sc.Conn(), nil
}

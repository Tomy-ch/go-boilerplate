package pgerror

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"syscall"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const valueText = "valuemark"

func newValueError(code string) *pgconn.PgError {
	return &pgconn.PgError{
		Severity: "ERROR", Code: code, Message: valueText, Detail: valueText, Hint: valueText, Where: valueText, InternalQuery: valueText,
	}
}

// newConnectError は、通信をせずに、接続先への接続を拒まれた失敗を作ります。
func newConnectError(t *testing.T) error {
	t.Helper()

	cfg, err := pgconn.ParseConfig("host=127.0.0.1 port=5432 user=app database=appdb sslmode=disable")
	require.NoError(t, err)
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) { return nil, syscall.ECONNREFUSED }
	_, err = pgconn.ConnectConfig(context.Background(), cfg)
	require.Error(t, err)

	return err
}

func TestSafeError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilはnilを返す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, SafeError(nil))
		})

		t.Run("PostgreSQLのエラーはSQLSTATEと名前と位置だけの文になる", func(t *testing.T) {
			t.Parallel()

			cause := newValueError("23514")
			cause.TableName, cause.ColumnName, cause.DataTypeName = "orders", "code", "order_code"
			cause.ConstraintName, cause.Position = "orders_code_check", 15

			assert.Equal(t,
				"ERROR (SQLSTATE 23514) table=orders column=code type=order_code constraint=orders_code_check position=15",
				SafeError(cause).Error())
		})

		t.Run("SQLの誤りと権限の種類でも説明の文を載せない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "ERROR (SQLSTATE 42P01)", SafeError(newValueError("42P01")).Error())
		})

		t.Run("引数の変換の失敗は何番目の引数かだけの文になる", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.Wrap(xerrors.New(valueText), "failed to encode args[2]")

			assert.Equal(t, "failed to encode args[2]", SafeError(cause).Error())
		})

		t.Run("列の読み取りの失敗は何番目の列かだけの文になる", func(t *testing.T) {
			t.Parallel()

			cause := pgx.ScanArgError{ColumnIndex: 3, FieldName: valueText, Err: xerrors.New(valueText)}

			assert.Equal(t, "can't scan into dest[3]", SafeError(cause).Error())
		})

		t.Run("接続の失敗は接続先と原因の文を残す", func(t *testing.T) {
			t.Parallel()

			cause := newConnectError(t)

			got := SafeError(xerrors.Wrap(cause, valueText)).Error()

			assert.Equal(t, cause.Error(), got)
			assert.Contains(t, got, "127.0.0.1")
			assert.Contains(t, got, "connection refused")
		})

		t.Run("行なしは固定の文を残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, pgx.ErrNoRows.Error(), SafeError(pgx.ErrNoRows).Error())
			assert.Equal(t, sql.ErrNoRows.Error(), SafeError(sql.ErrNoRows).Error())
		})

		t.Run("閉じたプールの失敗は固定の文を残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "closed pool", SafeError(xerrors.New("closed pool")).Error())
		})

		t.Run("取り消しと期限切れは固定の文を残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "context canceled", SafeError(context.Canceled).Error())
			assert.Equal(t, "context deadline exceeded", SafeError(context.DeadlineExceeded).Error())
		})

		t.Run("通信の失敗は種類の文になる", func(t *testing.T) {
			t.Parallel()

			cause := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}

			assert.Contains(t, SafeError(cause).Error(), "connection reset")
		})

		t.Run("知らないエラーは型の名前だけの文になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "database driver error (pgerror.mockNetError)", SafeError(mockNetError{}).Error())
		})

		t.Run("替えた後のエラーをもう一度通しても文は変わらない", func(t *testing.T) {
			t.Parallel()

			once := SafeError(newValueError("22P02"))

			assert.Equal(t, once.Error(), SafeError(once).Error())
			assert.Equal(t, once.Error(), SafeError(xerrors.Wrap(once, valueText)).Error())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値を持つエラーをどう包んでも並べても、文にも詳細にも値を出さない", func(t *testing.T) {
			t.Parallel()

			carrier := newValueError("22P02")
			for _, known := range []error{
				context.DeadlineExceeded, context.Canceled, pgx.ErrNoRows, newConnectError(t), newValueError("42P01"),
				&net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET},
			} {
				for _, cause := range []error{
					xerrors.Wrap(known, valueText), xerrors.Join(carrier, known), xerrors.Join(known, carrier),
					xerrors.Join(xerrors.New(valueText), known), xerrors.Join(known, xerrors.New(valueText)),
				} {
					got := SafeError(cause)

					assert.NotContains(t, got.Error(), valueText)
					assert.NotContains(t, fmt.Sprintf("%+v", got), valueText)
					assert.NotContains(t, xerrors.StackTrace(xerrors.Wrap(got, "call")), valueText)
				}
			}
		})
	})
}

func Test_safeError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み直した文を返す", func(t *testing.T) {
			t.Parallel()

			err := &safeError{text: "safe", cause: xerrors.New(valueText)}

			assert.Equal(t, "safe", err.Error())
		})
	})
}

func Test_safeError_Is(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーに当たるかを返す", func(t *testing.T) {
			t.Parallel()

			err := &safeError{text: "safe", cause: pgx.ErrNoRows}

			assert.True(t, err.Is(pgx.ErrNoRows))
			assert.True(t, err.Is(sql.ErrNoRows))
			assert.False(t, err.Is(context.Canceled))
		})
	})
}

func Test_safeError_As(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーから型の値を取り出す", func(t *testing.T) {
			t.Parallel()

			cause := newValueError("23505")
			err := &safeError{text: "safe", cause: cause}

			var pgErr *pgconn.PgError
			require.True(t, err.As(&pgErr))
			assert.Same(t, cause, pgErr)
			var netErr net.Error
			assert.False(t, err.As(&netErr))
		})
	})
}

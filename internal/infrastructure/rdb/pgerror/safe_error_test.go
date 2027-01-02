package pgerror

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const valueText = "valuemark"

func newValueError(code string) *pgconn.PgError {
	return &pgconn.PgError{
		Severity: "ERROR", Code: code, Message: valueText, Detail: valueText, Hint: valueText, Where: valueText, InternalQuery: valueText,
	}
}

// newConnectError は、通信をせずに、cause で終わった接続の失敗を作ります。
func newConnectError(t *testing.T, cause error) error {
	t.Helper()

	cfg, err := pgconn.ParseConfig("host=127.0.0.1 port=5432 user=app database=appdb sslmode=disable")
	require.NoError(t, err)
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) { return nil, cause }
	_, err = pgconn.ConnectConfig(context.Background(), cfg)
	require.Error(t, err)

	return err
}

// newRefusedError は、ホスト名の入った接続先を持つ、通信の失敗を作ります。
func newRefusedError() error {
	return &net.OpError{Op: "read", Net: "tcp", Addr: &net.UnixAddr{Name: valueText, Net: "unix"}, Err: syscall.ECONNRESET}
}

func newSQLScanError() error {
	return xerrors.Wrap(xerrors.New(valueText), "sql: Scan error on column index 3, name "+strconv.Quote(valueText))
}

// requireNoValue は、known をどう包んでも並べても、替えた後の文にも詳細にも valueText が出ないことを確かめます。
func requireNoValue(t *testing.T, known error) {
	t.Helper()

	carrier := newValueError("22P02")
	for _, cause := range []error{
		xerrors.Wrap(known, valueText), xerrors.Join(carrier, known), xerrors.Join(known, carrier),
		xerrors.Join(xerrors.New(valueText), known), xerrors.Join(known, xerrors.New(valueText)),
	} {
		got := SafeError(cause)

		require.Zero(t, strings.Count(got.Error(), valueText), "元のエラーの文が残った")
		require.Zero(t, strings.Count(fmt.Sprintf("%+v", got), valueText), "元のエラーの文が残った")
		require.Zero(t, strings.Count(xerrors.StackTrace(xerrors.Wrap(got, "call")), valueText), "元のエラーの文が残った")
	}
}

func TestSafeError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilはnilを返す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, SafeError(nil))
		})

		t.Run("文だけを替えて元のエラーの判定を保つ", func(t *testing.T) {
			t.Parallel()

			cause := newValueError("22P02")

			got := SafeError(cause)

			assert.Equal(t, "ERROR (SQLSTATE 22P02)", got.Error())
			require.ErrorIs(t, got, cause)
		})

		t.Run("PostgreSQLのエラーは包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, newValueError("42P01"))
		})

		t.Run("接続の失敗は包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, newConnectError(t, syscall.ECONNREFUSED))
		})

		t.Run("行なしは包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, pgx.ErrNoRows)
		})

		t.Run("取り消しは包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, context.Canceled)
		})

		t.Run("期限切れは包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, context.DeadlineExceeded)
		})

		t.Run("通信の失敗は包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, newRefusedError())
		})

		t.Run("引数の変換の失敗は包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, xerrors.Wrap(xerrors.New(valueText), "failed to encode args[0]"))
		})

		t.Run("列の読み取りの失敗は包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, pgx.ScanArgError{FieldName: valueText, Err: xerrors.New(valueText)})
		})

		t.Run("database/sqlの列の読み取りの失敗は、列の番号だけの文になる", func(t *testing.T) {
			t.Parallel()

			err := newSQLScanError()

			requireNoValue(t, err)
			assert.Equal(t, "sql: Scan error on column index 3", SafeError(err).Error())
		})

		t.Run("database/sqlの失敗は、固定の文だけになる", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, driver.ErrBadConn)
			assert.Equal(t, driver.ErrBadConn.Error(), SafeError(xerrors.Wrap(driver.ErrBadConn, valueText)).Error())
		})

		t.Run("GORMの失敗は、固定の文だけになる", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, gorm.ErrMissingWhereClause)
			assert.Equal(t, gorm.ErrMissingWhereClause.Error(), SafeError(xerrors.Wrap(gorm.ErrMissingWhereClause, valueText)).Error())
		})

		t.Run("型のあるnilは、panicせず型の名前だけの文になる", func(t *testing.T) {
			t.Parallel()

			var err *pgconn.PgError

			assert.Equal(t, "database driver error (*pgconn.PgError)", SafeError(err).Error())
		})

		t.Run("取り消しと重なった接続の失敗は、取り消しの文になる", func(t *testing.T) {
			t.Parallel()

			got := SafeError(xerrors.Join(context.Canceled, driver.ErrBadConn))

			assert.Equal(t, "context canceled", got.Error())
			require.ErrorIs(t, got, context.Canceled)
			require.ErrorIs(t, got, driver.ErrBadConn)
		})

		t.Run("期限切れと重なった接続の失敗は、期限切れの文になる", func(t *testing.T) {
			t.Parallel()

			got := SafeError(xerrors.Join(context.DeadlineExceeded, driver.ErrBadConn))

			assert.Equal(t, "context deadline exceeded", got.Error())
			require.ErrorIs(t, got, context.DeadlineExceeded)
			require.ErrorIs(t, got, driver.ErrBadConn)
		})

		t.Run("閉じたプールの失敗は包んでも並べても値を出さない", func(t *testing.T) {
			t.Parallel()
			requireNoValue(t, xerrors.New("closed pool"))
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

func Test_safeText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("替えた後の文を、PostgreSQLのエラーより優先する", func(t *testing.T) {
			t.Parallel()

			once := SafeError(xerrors.New(valueText))

			assert.Equal(t, once.Error(), safeText(xerrors.Join(newValueError("22P02"), once)))
		})

		t.Run("接続の失敗の文を、PostgreSQLのエラーより優先する", func(t *testing.T) {
			t.Parallel()

			connect := newConnectError(t, syscall.ECONNREFUSED)

			assert.Equal(t, connect.Error(), safeText(xerrors.Join(newValueError("22P02"), connect)))
		})

		t.Run("PostgreSQLのエラーの文を、列の読み取りの失敗より優先する", func(t *testing.T) {
			t.Parallel()

			scan := pgx.ScanArgError{ColumnIndex: 3, Err: xerrors.New(valueText)}

			assert.Equal(t, "ERROR (SQLSTATE 22P02)", safeText(xerrors.Join(scan, newValueError("22P02"))))
		})

		t.Run("列の読み取りの失敗の文を、固定の文より優先する", func(t *testing.T) {
			t.Parallel()

			scan := pgx.ScanArgError{ColumnIndex: 3, Err: xerrors.New(valueText)}

			assert.Equal(t, "can't scan into dest[3]", safeText(xerrors.Join(pgx.ErrNoRows, scan)))
		})

		t.Run("引数の変換の失敗の文を、固定の文より優先する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "failed to encode args[1]", safeText(xerrors.Wrap(context.Canceled, "failed to encode args[1]")))
		})

		t.Run("固定の文を、通信の失敗より優先する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, pgx.ErrTxClosed.Error(), safeText(xerrors.Join(newRefusedError(), pgx.ErrTxClosed)))
		})

		t.Run("通信の失敗は、接続先の名前を除いた文になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "read tcp: connection reset by peer", safeText(newRefusedError()))
		})

		t.Run("取り消しと期限切れは固定の文になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "context canceled", safeText(context.Canceled))
			assert.Equal(t, "context deadline exceeded", safeText(context.DeadlineExceeded))
		})

		t.Run("どの規則にも当たらなければ型の名前だけの文になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "database driver error (pgerror.mockNetError)", safeText(mockNetError{}))
		})
	})
}

func Test_rebuiltText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包まれていても替えた後の文を返す", func(t *testing.T) {
			t.Parallel()

			got, ok := rebuiltText(xerrors.Wrap(&safeError{text: "safe", cause: xerrors.New(valueText)}, valueText))

			assert.True(t, ok)
			assert.Equal(t, "safe", got)
		})

		t.Run("替えていないエラーには当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := rebuiltText(xerrors.New(valueText))

			assert.False(t, ok)
		})
	})
}

func Test_connectText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続を拒まれた失敗は、接続先と原因の文を残し、外側の文を除く", func(t *testing.T) {
			t.Parallel()

			cause := newConnectError(t, syscall.ECONNREFUSED)

			got, ok := connectText(xerrors.Wrap(cause, valueText))

			assert.True(t, ok)
			assert.Equal(t, cause.Error(), got)
			assert.Contains(t, got, "127.0.0.1")
			assert.Contains(t, got, "connection refused")
		})

		t.Run("原因がPostgreSQLのエラーでも、原因の文を残す", func(t *testing.T) {
			t.Parallel()

			got, ok := connectText(newConnectError(t, &pgconn.PgError{Severity: "FATAL", Code: "53300", Message: "too many clients"}))

			assert.True(t, ok)
			assert.Contains(t, got, "127.0.0.1")
			assert.Contains(t, got, "too many clients")
		})

		t.Run("接続の失敗でなければ当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := connectText(newValueError("22P02"))

			assert.False(t, ok)
		})
	})
}

func Test_serverText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQLSTATEと名前と位置だけの文になる", func(t *testing.T) {
			t.Parallel()

			cause := newValueError("23514")
			cause.TableName, cause.ColumnName, cause.DataTypeName = "orders", "code", "order_code"
			cause.ConstraintName, cause.Position = "orders_code_check", 15

			got, ok := serverText(cause)

			assert.True(t, ok)
			assert.Equal(t,
				"ERROR (SQLSTATE 23514) table=orders column=code type=order_code constraint=orders_code_check position=15", got)
		})

		t.Run("名前と位置が無ければ、その項目を載せない", func(t *testing.T) {
			t.Parallel()

			got, ok := serverText(newValueError("42P01"))

			assert.True(t, ok)
			assert.Equal(t, "ERROR (SQLSTATE 42P01)", got)
		})

		t.Run("PostgreSQLのエラーでなければ当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := serverText(pgx.ErrNoRows)

			assert.False(t, ok)
		})
	})
}

func Test_scanText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何番目の列かだけの文になる", func(t *testing.T) {
			t.Parallel()

			got, ok := scanText(pgx.ScanArgError{ColumnIndex: 3, FieldName: valueText, Err: xerrors.New(valueText)})

			assert.True(t, ok)
			assert.Equal(t, "can't scan into dest[3]", got)
		})

		t.Run("列の読み取りの失敗でなければ当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := scanText(xerrors.New(valueText))

			assert.False(t, ok)
		})
	})
}

func Test_sqlScanText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何番目の列かだけの文になる", func(t *testing.T) {
			t.Parallel()

			got, ok := sqlScanText(newSQLScanError())

			assert.True(t, ok)
			assert.Equal(t, "sql: Scan error on column index 3", got)
		})

		t.Run("文の途中にある同じ形の文字には当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := sqlScanText(xerrors.New(valueText + ` sql: Scan error on column index 3, name "code"`))

			assert.False(t, ok)
		})

		t.Run("4桁の番号に当たる", func(t *testing.T) {
			t.Parallel()

			got, ok := sqlScanText(xerrors.New(`sql: Scan error on column index 1234, name "code"`))

			assert.True(t, ok)
			assert.Equal(t, "sql: Scan error on column index 1234", got)
		})

		t.Run("5桁以上の数字には当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := sqlScanText(xerrors.New(`sql: Scan error on column index 12345, name "code"`))

			assert.False(t, ok)
		})

		t.Run("番号の後の区切りが違えば当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := sqlScanText(xerrors.New("sql: Scan error on column index 3: " + valueText))

			assert.False(t, ok)
		})
	})
}

func Test_encodeText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何番目の引数かだけの文になる", func(t *testing.T) {
			t.Parallel()

			got, ok := encodeText(xerrors.Wrap(xerrors.New(valueText), "failed to encode args[65534]"))

			assert.True(t, ok)
			assert.Equal(t, "failed to encode args[65534]", got)
		})

		t.Run("文の途中にある同じ形の文字には当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := encodeText(xerrors.New(valueText + " failed to encode args[12345]"))

			assert.False(t, ok)
		})

		t.Run("引数の上限を超える桁の数字には当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := encodeText(xerrors.New("failed to encode args[123456]"))

			assert.False(t, ok)
		})
	})
}

func Test_fixedText(t *testing.T) {
	t.Parallel()

	// requireFixed は、err が want の文になることを確かめます。
	requireFixed := func(t *testing.T, want string, err error) {
		t.Helper()

		got, ok := fixedText(err)

		require.True(t, ok)
		require.Equal(t, want, got)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pgxの行なしは固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, "no rows in result set", xerrors.Wrap(pgx.ErrNoRows, valueText))
		})

		t.Run("database/sqlの行なしは固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, "sql: no rows in result set", xerrors.Wrap(sql.ErrNoRows, valueText))
		})

		t.Run("行が多すぎる失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, pgx.ErrTooManyRows.Error(), xerrors.Wrap(pgx.ErrTooManyRows, valueText))
		})

		t.Run("閉じたトランザクションの失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, pgx.ErrTxClosed.Error(), xerrors.Wrap(pgx.ErrTxClosed, valueText))
		})

		t.Run("確定が巻き戻しになった失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, pgx.ErrTxCommitRollback.Error(), xerrors.Wrap(pgx.ErrTxCommitRollback, valueText))
		})

		t.Run("閉じた接続の失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, pgconn.ErrConnClosed.Error(), xerrors.Wrap(pgconn.ErrConnClosed, valueText))
		})

		t.Run("閉じたプールの失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, "closed pool", xerrors.New("closed pool"))
		})

		t.Run("使用中の接続の失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, "conn busy", xerrors.New("conn busy"))
		})

		t.Run("引数の数の誤りは、数を除いた固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, "mismatched param and argument count", xerrors.New("expected 2 arguments, got 123456"))
			requireFixed(t, "mismatched param and argument count", xerrors.New("mismatched param and argument count"))
		})

		t.Run("固定の文でも、外側に文があれば当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := fixedText(xerrors.Wrap(xerrors.New("closed pool"), valueText))

			assert.False(t, ok)
		})
	})
}

func Test_adapterText(t *testing.T) {
	t.Parallel()

	requireFixed := func(t *testing.T, want error) {
		t.Helper()

		got, ok := adapterText(xerrors.Wrap(want, valueText))

		require.True(t, ok)
		require.Equal(t, want.Error(), got)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わったトランザクションの失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, sql.ErrTxDone)
		})

		t.Run("返した接続の失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, sql.ErrConnDone)
		})

		t.Run("切れた接続の失敗は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, driver.ErrBadConn)
		})

		t.Run("GORMの行なしは固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, gorm.ErrRecordNotFound)
		})

		t.Run("GORMの条件なしの更新は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, gorm.ErrMissingWhereClause)
		})

		t.Run("GORMの無い列の指定は固定の文になる", func(t *testing.T) {
			t.Parallel()
			requireFixed(t, gorm.ErrInvalidField)
		})

		t.Run("どれでもなければ当たらない", func(t *testing.T) {
			t.Parallel()

			_, ok := adapterText(xerrors.New(valueText))

			assert.False(t, ok)
		})
	})
}

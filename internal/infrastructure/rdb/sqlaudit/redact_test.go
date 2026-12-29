package sqlaudit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const canary = "sqlaudit-canary"

func TestRedactError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーが無ければ nil", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, RedactError(nil))
		})

		for name, err := range map[string]error{
			"サーバーの拒否": &pgconn.PgError{
				Severity: "ERROR", Code: "22P02", Message: canary, Detail: canary, Hint: canary, Where: canary, ConstraintName: canary,
			},
			"再試行できる拒否":           &pgconn.PgError{Severity: "ERROR", Code: "40001", Message: canary},
			"行が無い":               xerrors.Wrap(pgx.ErrNoRows, canary),
			"database/sql で行が無い": xerrors.Wrap(sql.ErrNoRows, canary),
			"GORM で行が無い":         xerrors.Wrap(gorm.ErrRecordNotFound, canary),
			"使えない接続":             xerrors.Wrap(driver.ErrBadConn, canary),
			"キャンセル":              xerrors.Wrap(context.Canceled, canary),
			"期限切れ":               xerrors.Wrap(context.DeadlineExceeded, canary),
			"接続の障害":              &net.OpError{Op: "read", Net: canary, Err: xerrors.New(canary)},
			"分類の無いエラー":           xerrors.New(canary),
		} {
			t.Run(name+"は、分類を保ったまま元の文を落とす", func(t *testing.T) {
				t.Parallel()
				got := RedactError(err)
				require.Error(t, got)
				assert.NotContains(t, got.Error(), canary)
				assert.Equal(t, pgerror.IsUnavailable(err), pgerror.IsUnavailable(got))
				assert.Equal(t, pgerror.IsNoRows(err), pgerror.IsNoRows(got))
				assert.Equal(t, pgerror.IsRetryableTxError(err), pgerror.IsRetryableTxError(got))
				for _, sentinel := range []error{pgx.ErrNoRows, context.Canceled, context.DeadlineExceeded} {
					assert.Equal(t, xerrors.Is(err, sentinel), xerrors.Is(got, sentinel), sentinel)
				}
			})
		}

		t.Run("サーバーのエラーは SQLSTATE と重さだけを残す", func(t *testing.T) {
			t.Parallel()
			var got *pgconn.PgError
			require.ErrorAs(t, RedactError(&pgconn.PgError{Severity: "FATAL", Code: "57P01", Detail: canary}), &got)
			assert.Equal(t, &pgconn.PgError{
				Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01", Message: redactedText,
			}, got)
		})
	})
}

func Test_severityOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語によらない重さを優先し、無ければ表示用の重さを使う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "ERROR", severityOf(&pgconn.PgError{Severity: "FEHLER", SeverityUnlocalized: "ERROR"}))
			assert.Equal(t, "FATAL", severityOf(&pgconn.PgError{Severity: "FATAL"}))
		})
	})
}

func Test_redactedNetError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定の文字列を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, redactedText, redactedNetError{timeout: true}.Error())
		})
	})
}

func Test_redactedNetError_Timeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーが期限切れだったかを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, redactedNetError{timeout: true}.Timeout())
			assert.False(t, redactedNetError{}.Timeout())
		})
	})
}

func Test_redactedNetError_Temporary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一時的とは扱わない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, redactedNetError{timeout: true}.Temporary())
		})
	})
}

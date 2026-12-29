package sqlaudit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const (
	redactedText  = "redacted"
	unlistedShape = "<unlisted>"
)

var errRedacted = xerrors.New("redacted driver error")

type redactedNetError struct{ timeout bool }

// Error は、元の文を含まない固定の文字列を返します。
func (redactedNetError) Error() string { return redactedText }

// Timeout は、元のエラーが期限切れだったかを返します。
func (e redactedNetError) Timeout() bool { return e.timeout }

// Temporary は、常に false を返します。
func (redactedNetError) Temporary() bool { return false }

// RedactError は、分類に使う種類だけを残した err の写しを返します。残すのは SQLSTATE と重さ、キャンセル、
// 期限切れ、接続障害、行が無いことの別で、エラー文、詳細、制約名は残しません。
func RedactError(err error) error {
	if err == nil {
		return nil
	}
	var kept []error
	for _, sentinel := range []error{
		pgx.ErrNoRows, sql.ErrNoRows, gorm.ErrRecordNotFound, context.Canceled, context.DeadlineExceeded, driver.ErrBadConn,
	} {
		if xerrors.Is(err, sentinel) {
			kept = append(kept, sentinel)
		}
	}
	var pgErr *pgconn.PgError
	if xerrors.As(err, &pgErr) {
		kept = append(kept, &pgconn.PgError{
			Severity: severityOf(pgErr), SeverityUnlocalized: severityOf(pgErr), Code: pgErr.Code, Message: redactedText,
		})
	}
	var netErr net.Error
	if xerrors.As(err, &netErr) {
		kept = append(kept, redactedNetError{timeout: netErr.Timeout()})
	}
	if len(kept) == 0 {
		return errRedacted
	}
	return xerrors.Join(kept...)
}

func severityOf(err *pgconn.PgError) string {
	if err.SeverityUnlocalized != "" {
		return err.SeverityUnlocalized
	}
	return err.Severity
}

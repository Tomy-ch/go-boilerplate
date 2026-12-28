package pgerror

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// argumentCountText は、SQL の引数の数が合わないときの文です。
const argumentCountText = "mismatched param and argument count"

var (
	// fixedErrors は、文が固定で、値を含まないエラーです。
	fixedErrors = []error{
		pgx.ErrNoRows, sql.ErrNoRows, pgx.ErrTooManyRows, pgx.ErrTxClosed, pgx.ErrTxCommitRollback, pgconn.ErrConnClosed,
	}
	// fixedTexts は、文で照合する、値を含まない固定の文です。
	fixedTexts = []string{
		"closed pool", "conn busy", argumentCountText,
		"cannot use QueryExecModeCacheStatement with disabled statement cache",
		"cannot use QueryExecModeCacheDescribe with disabled description cache",
	}
	// adapterErrors は、database/sql と GORM が返す、文が固定で、値を含まないエラーです。
	adapterErrors = []error{
		sql.ErrTxDone, sql.ErrConnDone, driver.ErrBadConn,
		gorm.ErrRecordNotFound, gorm.ErrMissingWhereClause, gorm.ErrInvalidField,
	}
	// sqlScanPattern は、sqlScanText が照合する、列の番号までの形です。
	sqlScanPattern = regexp.MustCompile(`^(sql: Scan error on column index \d{1,4}), name "`)
	// encodeArgPattern は、pgx が変換の失敗の先頭に付ける番号です。途中や、引数の上限（65535 個）を超える桁には当てません。
	encodeArgPattern     = regexp.MustCompile(`^failed to encode args\[\d{1,5}\]`)
	argumentCountPattern = regexp.MustCompile(`^expected \d+ arguments, got \d+$`)
)

// safeError は、組み直した文だけを見せ、判定は元のエラーに委ねるエラーです。
type safeError struct {
	text  string
	cause error
}

// SafeError は、DB のエラーの文を、決まった項目だけの文に替えたエラーを返します。
// errors.Is と errors.As の判定は、xerrors の規則で元のエラーに委ねます。err が nil なら nil を返します。
//
// 載せるのは、深刻度、SQLSTATE、表・列・型・制約の名前、SQL の中の位置、変換に失敗した引数や列の番号、固定の文、
// 通信の失敗の種類、型の名前です。PostgreSQL が返した説明の文と、包んでいる側の文は載せません。
// 接続の失敗だけは、接続先と原因の文をそのまま残します。
func SafeError(err error) error {
	if err == nil {
		return nil
	}
	return &safeError{text: safeText(err), cause: err}
}

// Error は、組み直した文を返します。
func (e *safeError) Error() string {
	return e.text
}

// Is は、元のエラーが target に当たるかを、xerrors.Is の規則で返します。
func (e *safeError) Is(target error) bool {
	return xerrors.Is(e.cause, target)
}

// As は、元のエラーから target の型の値を取り出します。
func (e *safeError) As(target any) bool {
	return xerrors.As(e.cause, target)
}

// safeText は、規則に当たらないエラーと、型のある nil のように文を作れないエラーを、型の名前だけの文にします。
func safeText(err error) (text string) {
	unknown := fmt.Sprintf("database driver error (%T)", err)
	defer func() {
		if recover() != nil {
			text = unknown
		}
	}()
	rules := []func(error) (string, bool){
		rebuiltText, connectText, serverText, scanText, sqlScanText, encodeText, fixedText,
		httpclient.SafeTransportText, adapterText,
	}
	for _, rule := range rules {
		if text, ok := rule(err); ok {
			return text
		}
	}
	return unknown
}

func rebuiltText(err error) (string, bool) {
	var safe *safeError
	if !xerrors.As(err, &safe) {
		return "", false
	}
	return safe.text, true
}

// connectText は、接続の失敗の文を、接続先の設定と原因を含めてそのまま返します。
// 接続中に引数つきの SQL を実行する設定（AfterConnect など）を足すと、その引数が文に入り得ます。
func connectText(err error) (string, bool) {
	var connect *pgconn.ConnectError
	if !xerrors.As(err, &connect) {
		return "", false
	}
	return connect.Error(), true
}

func serverText(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if !xerrors.As(err, &pgErr) {
		return "", false
	}
	var b strings.Builder
	b.WriteString(pgErr.Severity + " (SQLSTATE " + pgErr.Code + ")")
	for _, item := range []struct{ key, name string }{
		{key: "table", name: pgErr.TableName},
		{key: "column", name: pgErr.ColumnName},
		{key: "type", name: pgErr.DataTypeName},
		{key: "constraint", name: pgErr.ConstraintName},
	} {
		if item.name != "" {
			b.WriteString(" " + item.key + "=" + item.name)
		}
	}
	if pgErr.Position > 0 {
		b.WriteString(" position=" + strconv.Itoa(int(pgErr.Position)))
	}
	return b.String(), true
}

func scanText(err error) (string, bool) {
	var scan pgx.ScanArgError
	if !xerrors.As(err, &scan) {
		return "", false
	}
	return "can't scan into dest[" + strconv.Itoa(scan.ColumnIndex) + "]", true
}

// sqlScanText は、database/sql の列の読み取りの失敗から、何番目の列かだけを取り出し、列の名前と原因は返しません。
// database/sql はこの失敗に型を持たせていません。
func sqlScanText(err error) (string, bool) {
	found := sqlScanPattern.FindStringSubmatch(err.Error())
	if found == nil {
		return "", false
	}
	return found[1], true
}

// encodeText は、引数の変換の失敗から、何番目の引数かだけを取り出します。pgx はこの失敗に型を持たせていません。
func encodeText(err error) (string, bool) {
	text := encodeArgPattern.FindString(err.Error())
	return text, text != ""
}

func fixedText(err error) (string, bool) {
	for _, fixed := range fixedErrors {
		if xerrors.Is(err, fixed) {
			return fixed.Error(), true
		}
	}
	text := err.Error()
	if argumentCountPattern.MatchString(text) {
		return argumentCountText, true
	}
	return text, slices.Contains(fixedTexts, text)
}

// adapterText は、一致した adapterErrors の文を返します。
func adapterText(err error) (string, bool) {
	for _, fixed := range adapterErrors {
		if xerrors.Is(err, fixed) {
			return fixed.Error(), true
		}
	}
	return "", false
}

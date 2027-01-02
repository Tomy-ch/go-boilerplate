package driver

import (
	"math"
	"strconv"
	"time"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
)

const (
	// VALUES で始めるのは、計測の operation を、戻す文と同じ other にするため。
	setLockTimeoutSQL   = "VALUES (set_config('lock_timeout', ?, true))"
	resetLockTimeoutSQL = "SET LOCAL lock_timeout TO DEFAULT"
)

var (
	errLockTimeoutRange     = xerrors.New("lock_timeout must be whole milliseconds between 1 and 2147483647")
	errLockTimeoutOutsideTx = xerrors.New("lock_timeout can be set only inside a transaction")
)

// SetLocalLockTimeout は、db のトランザクションが終わるまで、ロックを待つ時間の上限を d にします。
// d は 1 から 2147483647 までの整数のミリ秒です。トランザクションの外では、文を送らずにエラーを返します。
func SetLocalLockTimeout(db *gorm.DB, d time.Duration) error {
	ms := d.Milliseconds()
	if ms < 1 || ms > math.MaxInt32 || d%time.Millisecond != 0 {
		return xerrors.Wrap(errLockTimeoutRange, d.String())
	}
	return execLockTimeout(db, setLockTimeoutSQL, strconv.FormatInt(ms, 10))
}

// ResetLocalLockTimeout は、ロックを待つ時間の上限を、接続を開いたときの値に戻します。
// トランザクションの外では、文を送らずにエラーを返します。
func ResetLocalLockTimeout(db *gorm.DB) error {
	return execLockTimeout(db, resetLockTimeoutSQL)
}

func execLockTimeout(db *gorm.DB, statement string, args ...any) error {
	if err := db.Statement.Context.Err(); err != nil {
		return err
	}
	if _, ok := db.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return errLockTimeoutOutsideTx
	}
	return db.Exec(statement, args...).Error
}

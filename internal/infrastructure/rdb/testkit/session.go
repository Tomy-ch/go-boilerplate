package testkit

import (
	"context"
	"database/sql"
	"strconv"
	"sync/atomic"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errOutsideTransaction = xerrors.New("ctx にトランザクションがありません")
	errInsideTransaction  = xerrors.New("ctx にトランザクションがあります")

	savepoints atomic.Int64
)

// LocalSetting は、PostgreSQL の設定の名前と値です。
type LocalSetting struct {
	Name  string
	Value string
}

// SetLocal は、ctx のトランザクションの間だけ、PostgreSQL の設定を変えます。
func SetLocal(ctx context.Context, db driver.DatabaseDriver, s LocalSetting) error {
	tx, err := transaction(ctx, db)
	if err != nil {
		return err
	}

	return tx.Exec("SELECT set_config($1, $2, true)", s.Name, s.Value).Error
}

// TruncateCascade は、table と、外部キーの参照をたどって届くすべての表を空にします。
// ほかのトランザクションとデッドロックし得るので、WithinTxE の中で呼び、エラーを返して再試行させてください。
func TruncateCascade(ctx context.Context, db driver.DatabaseDriver, table string) error {
	tx, err := transaction(ctx, db)
	if err != nil {
		return err
	}

	return tx.Exec("TRUNCATE " + pgx.Identifier{table}.Sanitize() + " CASCADE").Error
}

// Savepoint は、ctx のトランザクションに戻る地点を作り、そこまで戻す関数を返します。
// 文の失敗で中断したトランザクションも、戻すと続けて使えます。
func Savepoint(ctx context.Context, db driver.DatabaseDriver) (func() error, error) {
	tx, err := transaction(ctx, db)
	if err != nil {
		return nil, err
	}

	name := "testkit_" + strconv.FormatInt(savepoints.Add(1), 10)
	if err := tx.Exec("SAVEPOINT " + name).Error; err != nil {
		return nil, err
	}

	return func() error {
		return driver.Gorm(ctx, db).Exec("ROLLBACK TO SAVEPOINT " + name).Error
	}, nil
}

// TransactionTime は、ctx のトランザクションの開始の時刻を返します。
// 同じトランザクションの中で、DB の既定値 now() が入れる値と一致します。トランザクションが無ければ、いまの時刻です。
func TransactionTime(ctx context.Context, db driver.DatabaseDriver) (time.Time, error) {
	var now time.Time
	err := driver.Gorm(ctx, db).Raw("SELECT now()").Scan(&now).Error

	return now, err
}

// ColumnNames は、table の列の名前を、定義の順に返します。table にスキーマの名前は付けられません。
// 同じ名前の表が複数あれば、search_path で先に見つかる表の列です。
func ColumnNames(ctx context.Context, db driver.DatabaseDriver, table string) ([]string, error) {
	var names []string
	err := driver.Gorm(ctx, db).Raw(
		"SELECT attname::text FROM pg_attribute "+
			"WHERE attrelid = quote_ident($1)::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum", table,
	).Scan(&names).Error

	return names, err
}

// TryKeyShareLock は、table の id の行に FOR KEY SHARE のロックを、行のロックを待たずに取ります。取ったロックは、すぐに放します。
// ほかのトランザクションが FOR UPDATE で押さえていれば、PostgreSQL の lock_not_available（55P03）のエラーを返します。
// 表のロックは待ち、lock_timeout で切れたときも、同じ 55P03 です。
// それより弱いロックとは競合しないので、nil が返っても、行がロックされていないとは限りません。
// ctx にトランザクションがあると、エラーを返します。
func TryKeyShareLock(ctx context.Context, db driver.DatabaseDriver, table string, id uuid.UUID) error {
	if _, err := transaction(ctx, db); err == nil {
		return errInsideTransaction
	}

	var locked uuid.UUID

	name := clause.Expr{SQL: pgx.Identifier{table}.Sanitize()}

	return driver.Gorm(ctx, db).Raw("SELECT id FROM ? WHERE id = ? FOR KEY SHARE NOWAIT", name, id).Take(&locked).Error
}

func transaction(ctx context.Context, db driver.DatabaseDriver) (*gorm.DB, error) {
	g := driver.Gorm(ctx, db)
	if _, ok := g.Statement.ConnPool.(*sql.Tx); !ok {
		return nil, errOutsideTransaction
	}

	return g, nil
}

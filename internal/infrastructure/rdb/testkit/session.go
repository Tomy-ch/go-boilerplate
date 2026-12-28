package testkit

import (
	"context"
	"database/sql"
	"strconv"
	"sync/atomic"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

var (
	errOutsideTransaction = xerrors.New("ctx にトランザクションがありません")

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

// TruncateCascade は、table と、外部キーで table を参照する表を空にします。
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
// 同じトランザクションの中で、DB の既定値 now() が入れる値と一致します。
func TransactionTime(ctx context.Context, db driver.DatabaseDriver) (time.Time, error) {
	var now time.Time
	err := driver.Gorm(ctx, db).Raw("SELECT now()").Scan(&now).Error

	return now, err
}

// ColumnNames は、table の列の名前を、定義の順に返します。
func ColumnNames(ctx context.Context, db driver.DatabaseDriver, table string) ([]string, error) {
	var names []string
	err := driver.Gorm(ctx, db).Raw(
		"SELECT attname::text FROM pg_attribute "+
			"WHERE attrelid = quote_ident($1)::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum", table,
	).Scan(&names).Error

	return names, err
}

// transaction は、ctx のトランザクションで文を送る GORM の DB を返します。
// トランザクションが無いとエラーを返し、テストの変更が確定して残ることを防ぎます。
func transaction(ctx context.Context, db driver.DatabaseDriver) (*gorm.DB, error) {
	g := driver.Gorm(ctx, db)
	if _, ok := g.Statement.ConnPool.(*sql.Tx); !ok {
		return nil, errOutsideTransaction
	}

	return g, nil
}

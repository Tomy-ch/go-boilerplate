package testkit

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"

	"github.com/jackc/pgx/v5"
)

const savepointName = "testkit_savepoint"

// SetLocal は、ctx のトランザクションの間だけ、PostgreSQL の設定 setting を value に変えます。
// トランザクションの外で呼ぶと、次の文には効きません。
func SetLocal(ctx context.Context, db driver.DatabaseDriver, setting, value string) error {
	return driver.Gorm(ctx, db).Exec("SELECT set_config($1, $2, true)", setting, value).Error
}

// TruncateCascade は、table と、外部キーで table を参照する表を空にします。
// ほかのトランザクションとデッドロックし得るので、WithinTxE の中で呼び、エラーを返して再試行させてください。
func TruncateCascade(ctx context.Context, db driver.DatabaseDriver, table string) error {
	return driver.Gorm(ctx, db).Exec("TRUNCATE " + pgx.Identifier{table}.Sanitize() + " CASCADE").Error
}

// Savepoint は、ctx のトランザクションに戻る地点を作り、そこまで戻す関数を返します。
// 文の失敗で中断したトランザクションも、戻すと続けて使えます。
func Savepoint(ctx context.Context, db driver.DatabaseDriver) (func() error, error) {
	if err := driver.Gorm(ctx, db).Exec("SAVEPOINT " + savepointName).Error; err != nil {
		return nil, err
	}

	return func() error {
		return driver.Gorm(ctx, db).Exec("ROLLBACK TO SAVEPOINT " + savepointName).Error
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
		"SELECT column_name::text FROM information_schema.columns "+
			"WHERE table_schema = current_schema() AND table_name = $1 ORDER BY ordinal_position", table,
	).Scan(&names).Error

	return names, err
}

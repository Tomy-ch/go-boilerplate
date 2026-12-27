// Package migrate は、データベースマイグレーションのコアロジック（適用段数の分岐・無変更許容・dirty 復旧）を提供します。
package migrate

import (
	"context"

	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/golang-migrate/migrate/v4"
)

//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// errNegativeSteps は、適用段数に負値が指定された場合のエラーです。
var errNegativeSteps = xerrors.New("steps must be zero or positive")

// Migrator は、マイグレーションの操作と終了処理を提供します。
// Close は、マイグレーションソースとデータベースの終了エラーをこの順で返します。
type Migrator interface {
	Up() error
	Down() error
	Steps(n int) error
	Version() (version uint, dirty bool, err error)
	Force(version int) error
	Close() (source, database error)
}

// MigratorFactory は、対象 DB 名から Migrator を生成する関数型です。
type MigratorFactory func(database string) (Migrator, error)

func closeMigrator(ctx context.Context, logger logging.Logger, m Migrator, runErr error) {
	// ErrLockTimeout の後もドライバーのロック取得は続いており、Close はその完了を待つことがあります。
	if xerrors.Is(runErr, migrate.ErrLockTimeout) {
		logger.Warn(ctx, "skipped closing migrate resources after lock timeout",
			logging.Error(logging.ErrorKey, runErr),
		)
		return
	}

	srcErr, dbErr := m.Close()
	if srcErr == nil && dbErr == nil {
		return
	}

	fields := make([]*logging.Field, 0, 2)
	if srcErr != nil {
		fields = append(fields, logging.Error("source_error", srcErr))
	}
	if dbErr != nil {
		fields = append(fields, logging.Error("database_error", dbErr))
	}
	logger.Error(ctx, "failed to close migrate resources", fields...)
}

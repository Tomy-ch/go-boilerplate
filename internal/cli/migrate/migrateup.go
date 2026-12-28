package migrate

import (
	"context"
	"fmt"

	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/golang-migrate/migrate/v4"
)

// MigrateUpRun は、データベースマイグレーションを Up 方向に適用します。
// steps=0 なら全マイグレーションを適用し、正数なら段数分だけ適用します。steps が負の場合はエラーを返します。
// 既に最新の場合、steps=0 なら成功扱いで、正数なら os.ErrNotExist を返します。段数の途中で最新に達した場合は、進んだ分を残して migrate.ErrShortLimit を返します。
// 取得した Migrator は ErrLockTimeout の場合を除き閉じます。Close の失敗はログに記録し、マイグレーションの結果を返します。
func MigrateUpRun(steps int, database string, logger logging.Logger, newMigrator MigratorFactory) error {
	ctx := context.Background()

	if steps < 0 {
		err := xerrors.Wrap(errNegativeSteps, fmt.Sprintf("got %d", steps))
		logger.Named("migrateUpRun").Error(ctx, "invalid steps", logging.Error(logging.ErrorKey, err))
		return err
	}

	m, err := newMigrator(database)
	if err != nil {
		logger.Named("migrateUpRun.buildMigrateInstance").Error(ctx, "failed to create migrate instance",
			logging.Error(logging.ErrorKey, err),
		)
		return err
	}

	if steps == 0 {
		logger.Named("migrateUpRun").Info(ctx, "running full migration up")
	} else {
		logger.Named("migrateUpRun").Info(ctx, "running migration up steps", logging.Int("steps", steps))
	}
	runErr := executeMigrateUp(m, steps)
	closeMigrator(ctx, logger.Named("migrateUpRun.closeMigrator"), m, runErr)
	if runErr != nil {
		logger.Named("migrateUpRun.executeMigrateUp").Error(ctx, "migration failed",
			logging.Error(logging.ErrorKey, runErr),
		)
		return runErr
	}
	logger.Named("migrateUpRun").Info(ctx, "✅ migration completed")

	return nil
}

// executeMigrateUp は、steps が 0 なら全件、正なら段数指定で Up します。
func executeMigrateUp(m Migrator, steps int) error {
	var err error
	if steps == 0 {
		err = m.Up()
	} else {
		err = m.Steps(steps)
	}
	if err != nil && !xerrors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

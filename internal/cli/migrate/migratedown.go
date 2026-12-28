package migrate

import (
	"context"
	"fmt"

	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/xerrors"

	"github.com/golang-migrate/migrate/v4"
)

// MigrateDownRun は、データベースマイグレーションを Down 方向に適用します。
// steps=0 なら全マイグレーションをロールバックし、正数なら段数分だけ戻します。steps が負の場合はエラーを返します。
// 戻すものが無い場合、steps=0 なら成功扱いで、正数なら os.ErrNotExist を返します。段数の途中で戻すものが尽きた場合は、戻した分を残して migrate.ErrShortLimit を返します。
// 全件ロールバックでは、dirty 状態を現在のバージョンで解消してから巻き戻します。バージョンの記録が無い dirty 状態は解消できず、エラーを返します。
// 取得した Migrator は ErrLockTimeout の場合を除き閉じます。Close の失敗はログに記録し、マイグレーションの結果を返します。
func MigrateDownRun(steps int, database string, logger logging.Logger, newMigrator MigratorFactory) error {
	ctx := context.Background()

	if steps < 0 {
		// 負値を許すと符号反転で Up 方向へ進んでしまうため、Down コマンドでは弾きます。
		err := xerrors.Wrap(errNegativeSteps, fmt.Sprintf("got %d", steps))
		logger.Named("migrateDownRun").Error(ctx, "invalid steps", logging.Error(logging.ErrorKey, err))
		return err
	}

	m, err := newMigrator(database)
	if err != nil {
		logger.Named("migrateDownRun.buildMigrateInstance").Error(ctx, "failed to create migrate instance",
			logging.Error(logging.ErrorKey, err),
		)
		return err
	}

	var (
		runErr     error
		failedName string
		failedMsg  string
	)
	if steps == 0 {
		logger.Named("migrateDownRun").Info(ctx, "running full migration down")
		runErr = executeMigrateFullDown(m)
		failedName, failedMsg = "migrateDownRun.executeMigrateFullDown", "down migration failed"
	} else {
		logger.Named("migrateDownRun").Info(ctx, "running migration down steps", logging.Int("steps", steps))
		runErr = executeMigrateDownSteps(m, steps)
		failedName, failedMsg = "migrateDownRun.executeMigrateDownSteps", "down migration steps failed"
	}

	closeMigrator(ctx, logger.Named("migrateDownRun.closeMigrator"), m, runErr)
	if runErr != nil {
		logger.Named(failedName).Error(ctx, failedMsg, logging.Error(logging.ErrorKey, runErr))
		return runErr
	}

	logger.Named("migrateDownRun").Info(ctx, "✅ migration down completed")
	return nil
}

// executeMigrateDownSteps は、現在位置から steps 段だけ Down します。
func executeMigrateDownSteps(m Migrator, steps int) error {
	// golang-migrate の Steps は負数を渡すとその段数だけ Down するため、検証済みの正値を反転します。
	if err := m.Steps(-steps); err != nil && !xerrors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

// executeMigrateFullDown は、マイグレーションを全てダウングレードして、DBを初期状態に戻します。
func executeMigrateFullDown(m Migrator) error {
	// dirty 状態のままでは Down できないため、現在バージョンで整合を取り直してから巻き戻します。
	v, dirty, err := m.Version()
	if err != nil && !xerrors.Is(err, migrate.ErrNilVersion) {
		return err
	}
	if dirty {
		safeValue, err := safecast.UintToInt(v)
		if err != nil {
			return err
		}
		if err := m.Force(safeValue); err != nil {
			return err
		}
	}
	if err := m.Down(); err != nil && !xerrors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

package migrate

import (
	"context"
	"math"
	"os"
	"testing"

	mock_migrate "go-boilerplate/internal/cli/migrate/mock"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"github.com/golang-migrate/migrate/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// errBoom は、テスト用の任意の失敗を表すセンチネルエラーです。
var errBoom = xerrors.New("boom")

var errClose = xerrors.New("close failed")

// factoryReturning は、常に与えた Migrator を返す MigratorFactory を生成します。
func factoryReturning(m Migrator) MigratorFactory {
	return func(_ string) (Migrator, error) { return m, nil }
}

// factoryFailing は、常にエラーを返す MigratorFactory を生成します。
func factoryFailing(err error) MigratorFactory {
	return func(_ string) (Migrator, error) { return nil, err }
}

func TestMigrateUpRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップ未指定なら全件Upを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Up().Return(nil),
				m.EXPECT().Close().Return(nil, nil),
			)

			err := MigrateUpRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.NoError(t, err)
		})

		t.Run("全件Upで無変更ならErrNoChangeを握りつぶし成功扱いとする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Up().Return(migrate.ErrNoChange)

			err := MigrateUpRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.NoError(t, err)
		})

		t.Run("正のステップ数なら段数指定でUpを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Steps(2).Return(nil),
				m.EXPECT().Close().Return(nil, nil),
			)

			err := MigrateUpRun(2, "", logging.NewTestLogger(t), factoryReturning(m))
			require.NoError(t, err)
		})

		t.Run("Upが成功しCloseが失敗したらその失敗をErrorログに1件出して成功を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Up().Return(nil),
				m.EXPECT().Close().Return(nil, errClose),
			)
			logger, logs := logging.NewObservedTestLogger(t)

			err := MigrateUpRun(0, "", logger, factoryReturning(m))
			require.NoError(t, err)

			closing := logs.FilterMessage("failed to close migrate resources").All()
			require.Len(t, closing, 1)
			assert.Equal(t, "error", closing[0].Level.String())
			assert.Equal(t, errClose.Error(), closing[0].ContextMap()["database_error"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負のステップ数は検証で弾かれfactoryを呼ばない", func(t *testing.T) {
			t.Parallel()

			called := false
			factory := func(_ string) (Migrator, error) {
				called = true
				//nolint:nilnil // テスト用スタブのため意図的にnil,nilを返す
				return nil, nil
			}

			err := MigrateUpRun(-1, "", logging.NewTestLogger(t), factory)
			require.ErrorIs(t, err, errNegativeSteps)
			assert.False(t, called)
		})

		t.Run("migratorの生成に失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := MigrateUpRun(0, "", logging.NewTestLogger(t), factoryFailing(errBoom))
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("全件Upが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Up().Return(errBoom)

			err := MigrateUpRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("段数指定Upが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Steps(3).Return(errBoom)

			err := MigrateUpRun(3, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("段数指定Upで1段も進めなければErrNotExistを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Steps(1).Return(os.ErrNotExist)

			err := MigrateUpRun(1, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("Upが失敗しCloseも失敗した場合はUpのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Up().Return(errBoom),
				m.EXPECT().Close().Return(errClose, errClose),
			)

			err := MigrateUpRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, errBoom)
			require.NotErrorIs(t, err, errClose)
		})

		t.Run("UpがErrLockTimeoutならCloseを呼ばずにそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Up().Return(migrate.ErrLockTimeout)

			err := MigrateUpRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, migrate.ErrLockTimeout)
		})
	})
}

func TestMigrateDownRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップ未指定なら全件Downを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Version().Return(uint(3), false, nil),
				m.EXPECT().Down().Return(nil),
				m.EXPECT().Close().Return(nil, nil),
			)

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.NoError(t, err)
		})

		t.Run("ステップ未指定でdirty状態ならForceで整合を取ってから全件Downする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Version().Return(uint(4), true, nil),
				m.EXPECT().Force(4).Return(nil),
				m.EXPECT().Down().Return(nil),
				m.EXPECT().Close().Return(nil, nil),
			)

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.NoError(t, err)
		})

		t.Run("正のステップ数なら負数へ反転してDownを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Steps(-2).Return(nil),
				m.EXPECT().Close().Return(nil, nil),
			)

			err := MigrateDownRun(2, "", logging.NewTestLogger(t), factoryReturning(m))
			require.NoError(t, err)
		})

		t.Run("段数指定Downが成功しCloseが失敗したらその失敗をErrorログに1件出して成功を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Steps(-1).Return(nil),
				m.EXPECT().Close().Return(nil, errClose),
			)
			logger, logs := logging.NewObservedTestLogger(t)

			err := MigrateDownRun(1, "", logger, factoryReturning(m))
			require.NoError(t, err)

			closing := logs.FilterMessage("failed to close migrate resources").All()
			require.Len(t, closing, 1)
			assert.Equal(t, "error", closing[0].Level.String())
			assert.Equal(t, errClose.Error(), closing[0].ContextMap()["database_error"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負のステップ数は検証で弾かれUp方向への巻き戻しを防ぐ", func(t *testing.T) {
			t.Parallel()

			called := false
			factory := func(_ string) (Migrator, error) {
				called = true
				//nolint:nilnil // テスト用スタブのため意図的にnil,nilを返す
				return nil, nil
			}

			err := MigrateDownRun(-2, "", logging.NewTestLogger(t), factory)
			require.ErrorIs(t, err, errNegativeSteps)
			assert.False(t, called)
		})

		t.Run("migratorの生成に失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryFailing(errBoom))
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("全件Downが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Version().Return(uint(3), false, nil)
			m.EXPECT().Down().Return(errBoom)

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("段数指定Downが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Steps(-3).Return(errBoom)

			err := MigrateDownRun(3, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, errBoom)
		})

		t.Run("段数指定Downで1段も戻せなければErrNotExistを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			m.EXPECT().Steps(-1).Return(os.ErrNotExist)

			err := MigrateDownRun(1, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("全件Downが失敗しCloseも失敗した場合はDownのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			gomock.InOrder(
				m.EXPECT().Version().Return(uint(3), false, nil),
				m.EXPECT().Down().Return(errBoom),
				m.EXPECT().Close().Return(errClose, errClose),
			)

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, errBoom)
			require.NotErrorIs(t, err, errClose)
		})

		t.Run("全件DownのForceがErrLockTimeoutならDownもCloseも呼ばずにそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(4), true, nil)
			m.EXPECT().Force(4).Return(migrate.ErrLockTimeout)

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, migrate.ErrLockTimeout)
		})

		t.Run("全件DownがErrLockTimeoutならCloseを呼ばずにそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(3), false, nil)
			m.EXPECT().Down().Return(migrate.ErrLockTimeout)

			err := MigrateDownRun(0, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, migrate.ErrLockTimeout)
		})

		t.Run("段数指定DownがErrLockTimeoutならCloseを呼ばずにそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(-1).Return(migrate.ErrLockTimeout)

			err := MigrateDownRun(1, "", logging.NewTestLogger(t), factoryReturning(m))
			require.ErrorIs(t, err, migrate.ErrLockTimeout)
		})
	})
}

func Test_executeMigrateUp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップ未指定なら全件Upを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Up().Return(nil)

			require.NoError(t, executeMigrateUp(m, 0))
		})

		t.Run("全件Upで無変更ならErrNoChangeを握りつぶし成功扱いとする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Up().Return(migrate.ErrNoChange)

			require.NoError(t, executeMigrateUp(m, 0))
		})

		t.Run("正のステップ数なら段数指定でUpを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(2).Return(nil)

			require.NoError(t, executeMigrateUp(m, 2))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全件Upが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Up().Return(errBoom)

			require.ErrorIs(t, executeMigrateUp(m, 0), errBoom)
		})

		t.Run("段数指定Upが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(3).Return(errBoom)

			require.ErrorIs(t, executeMigrateUp(m, 3), errBoom)
		})

		t.Run("段数指定Upで1段も進めなければErrNotExistを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(1).Return(os.ErrNotExist)

			require.ErrorIs(t, executeMigrateUp(m, 1), os.ErrNotExist)
		})
	})
}

func Test_executeMigrateDownSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正のステップ数なら負数へ反転してDownを実行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(-2).Return(nil)

			require.NoError(t, executeMigrateDownSteps(m, 2))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Downが失敗した場合はそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(-3).Return(errBoom)

			require.ErrorIs(t, executeMigrateDownSteps(m, 3), errBoom)
		})

		t.Run("1段も戻せなければErrNotExistを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Steps(-1).Return(os.ErrNotExist)

			require.ErrorIs(t, executeMigrateDownSteps(m, 1), os.ErrNotExist)
		})
	})
}

func Test_executeMigrateFullDown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NilVersionは未適用として扱いそのままDownする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(0), false, migrate.ErrNilVersion)
			m.EXPECT().Down().Return(nil)

			require.NoError(t, executeMigrateFullDown(m))
		})

		t.Run("dirty時はForceで整合を取り直してからDownする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(5), true, nil)
			m.EXPECT().Force(5).Return(nil)
			m.EXPECT().Down().Return(nil)

			require.NoError(t, executeMigrateFullDown(m))
		})

		t.Run("Downが無変更ならErrNoChangeを握りつぶし成功扱いとする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(2), false, nil)
			m.EXPECT().Down().Return(migrate.ErrNoChange)

			require.NoError(t, executeMigrateFullDown(m))
		})

		t.Run("dirty時にForce後のDownがErrNoChangeでも成功扱いとする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(3), true, nil)
			m.EXPECT().Force(3).Return(nil)
			m.EXPECT().Down().Return(migrate.ErrNoChange)

			require.NoError(t, executeMigrateFullDown(m))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Version取得がErrNilVersion以外で失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(0), false, errBoom)

			require.ErrorIs(t, executeMigrateFullDown(m), errBoom)
		})

		t.Run("dirty時のForceが失敗した場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Version().Return(uint(5), true, nil)
			m.EXPECT().Force(5).Return(errBoom)

			require.ErrorIs(t, executeMigrateFullDown(m), errBoom)
		})

		t.Run("dirty時にバージョンがintへ変換できない場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			// MaxInt を超える uint は safecast でオーバーフロー検出され、Force/Down へ進まない。
			m.EXPECT().Version().Return(uint(math.MaxUint64), true, nil)

			require.Error(t, executeMigrateFullDown(m))
		})
	})
}

func Test_closeMigrator(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本体が成功しCloseも成功すればエラーログを出さない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, nil)
			assert.Equal(t, 0, logs.Len())
		})

		t.Run("本体がErrLockTimeout以外で失敗していてもCloseを呼ぶ", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, nil)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, errBoom)
			assert.Equal(t, 0, logs.Len())
		})

		t.Run("本体がErrLockTimeoutならCloseを呼ばずWarnを1件出す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, migrate.ErrLockTimeout)
			require.Equal(t, 1, logs.Len())
			assert.Equal(t, "warn", logs.All()[0].Level.String())
		})

		t.Run("ErrLockTimeoutが包まれていてもIsで判定しCloseを呼ばない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, xerrors.Wrap(migrate.ErrLockTimeout, "wrapped"))
			require.Equal(t, 1, logs.Len())
			assert.Equal(t, "warn", logs.All()[0].Level.String())
		})

		t.Run("sourceのCloseだけが失敗すればそのエラーをErrorログに1件出す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(errClose, nil)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, nil)
			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			assert.Equal(t, "error", entry.Level.String())
			assert.Equal(t, errClose.Error(), entry.ContextMap()["source_error"])
			assert.NotContains(t, entry.ContextMap(), "database_error")
		})

		t.Run("databaseのCloseだけが失敗すればそのエラーをErrorログに1件出す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(nil, errClose)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, nil)
			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			assert.Equal(t, "error", entry.Level.String())
			assert.Equal(t, errClose.Error(), entry.ContextMap()["database_error"])
			assert.NotContains(t, entry.ContextMap(), "source_error")
		})

		t.Run("sourceとdatabaseの両方のCloseが失敗すれば両方のエラーをErrorログに1件出す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			m := mock_migrate.NewMockMigrator(ctrl)
			m.EXPECT().Close().Return(errBoom, errClose)
			logger, logs := logging.NewObservedTestLogger(t)

			closeMigrator(context.Background(), logger, m, nil)
			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			assert.Equal(t, "error", entry.Level.String())
			assert.Equal(t, errBoom.Error(), entry.ContextMap()["source_error"])
			assert.Equal(t, errClose.Error(), entry.ContextMap()["database_error"])
		})
	})
}

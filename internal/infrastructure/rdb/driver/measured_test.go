package driver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type foreignDriver struct{ DatabaseDriver }

func newMeasurementConfigs(t *testing.T, edits ...func(*config.Loader)) (
	*config.DatabaseConfig, *config.OperatingSystemConfig, *config.DBConnectionConfig,
) {
	t.Helper()
	edits = append([]func(*config.Loader){
		func(in *config.Loader) { in.Database.Host = "localhost" },
	}, edits...)
	cfg := config.MockConfigForTest(t, edits...)
	return config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg)
}

func randomSchemaName(t *testing.T) string {
	t.Helper()
	b := make([]byte, 6)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return "txpoc_drv_" + hex.EncodeToString(b)
}

func createSchema(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	db := sharedTestDriver(t)
	_, err := db.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+pgx.Identifier{name}.Sanitize()+" CASCADE")
		require.NoError(t, err)
	})
}

func TestOpenSharedSQLDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("共有 pool から sql.DB を作り、閉じても pool は閉じない", func(t *testing.T) {
			t.Parallel()

			drv := newTestDriver(t)
			t.Cleanup(func() { require.NoError(t, drv.Close()) })

			sqlDB, err := OpenSharedSQLDB(drv)
			require.NoError(t, err)
			require.NotNil(t, sqlDB)

			ctx := context.Background()
			require.NoError(t, sqlDB.PingContext(ctx))
			require.NoError(t, sqlDB.Close())
			require.NoError(t, drv.Ping(ctx))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dbDriver 以外の DatabaseDriver は扱わない", func(t *testing.T) {
			t.Parallel()

			sqlDB, err := OpenSharedSQLDB(foreignDriver{})
			require.ErrorIs(t, err, ErrUnsupportedDriver)
			assert.Nil(t, sqlDB)
		})
	})
}

func TestNewMeasuredDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続は専用スキーマだけを実効の検索経路に持ち、application_name を名乗る", func(t *testing.T) {
			t.Parallel()

			schema := randomSchemaName(t)
			createSchema(t, schema)
			dbCfg, osCfg, dbConnCfg := newMeasurementConfigs(t)

			db, err := NewMeasuredDB(dbCfg, osCfg, dbConnCfg, MeasurementOptions{
				Schema: schema, ApplicationName: schema + "_app",
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })

			ctx := context.Background()
			var schemas []string
			require.NoError(t, db.QueryRow(ctx, "SELECT current_schemas(false)").Scan(&schemas))
			assert.Equal(t, []string{schema}, schemas)

			var appName string
			require.NoError(t, db.QueryRow(ctx, "SHOW application_name").Scan(&appName))
			assert.Equal(t, schema+"_app", appName)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないスキーマでは接続を pool に入れず失敗する", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, dbConnCfg := newMeasurementConfigs(t)

			db, err := NewMeasuredDB(dbCfg, osCfg, dbConnCfg, MeasurementOptions{Schema: randomSchemaName(t)})
			require.Error(t, err)
			assert.True(t, xerrors.Is(err, ErrUnexpectedSearchPath))
			assert.Nil(t, db)
		})

		t.Run("規則に合わないスキーマ名では接続を試みずに失敗する", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, dbConnCfg := newMeasurementConfigs(t)

			db, err := NewMeasuredDB(dbCfg, osCfg, dbConnCfg, MeasurementOptions{Schema: "public"})
			require.Error(t, err)
			assert.True(t, xerrors.Is(err, ErrInvalidMeasurementSchema))
			assert.Nil(t, db)
		})
	})
}

func Test_measuredPoolConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキーマと application_name を実行時パラメータに入れ、中継先へ向ける", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, _ := newMeasurementConfigs(t)

			poolCfg, err := measuredPoolConfig(dbCfg, osCfg, MeasurementOptions{
				Schema: "txpoc_cfg", ApplicationName: "txpoc_cfg_app", RelayAddr: "127.0.0.1:65000",
			})
			require.NoError(t, err)
			assert.Equal(t, "txpoc_cfg", poolCfg.ConnConfig.RuntimeParams["search_path"])
			assert.Equal(t, "txpoc_cfg_app", poolCfg.ConnConfig.RuntimeParams["application_name"])
			assert.Equal(t, "127.0.0.1", poolCfg.ConnConfig.Host)
			assert.Equal(t, uint16(65000), poolCfg.ConnConfig.Port)
			assert.Equal(t, dbCfg.DBName(), poolCfg.ConnConfig.Database)
			assert.NotNil(t, poolCfg.AfterConnect)
		})

		t.Run("中継先と application_name を省くと設定の接続先のまま名乗らない", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, _ := newMeasurementConfigs(t)

			poolCfg, err := measuredPoolConfig(dbCfg, osCfg, MeasurementOptions{Schema: "txpoc_cfg"})
			require.NoError(t, err)
			assert.Equal(t, dbCfg.Host(), poolCfg.ConnConfig.Host)
			assert.Equal(t, dbCfg.Port(), int(poolCfg.ConnConfig.Port))
			assert.NotContains(t, poolCfg.ConnConfig.RuntimeParams, "application_name")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキーマ名が規則に合わない", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, _ := newMeasurementConfigs(t)

			poolCfg, err := measuredPoolConfig(dbCfg, osCfg, MeasurementOptions{Schema: "other"})
			assert.True(t, xerrors.Is(err, ErrInvalidMeasurementSchema))
			assert.Nil(t, poolCfg)
		})

		t.Run("接続先が解析できない", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, _ := newMeasurementConfigs(t)

			poolCfg, err := measuredPoolConfig(dbCfg, osCfg, MeasurementOptions{Schema: "txpoc_cfg", RelayAddr: "127.0.0.1:notaport"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to parse DB config")
			assert.Nil(t, poolCfg)
		})
	})
}

func Test_validateMeasurementSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("txpoc_ で始まる英小文字・数字・下線の名前を受け付ける", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateMeasurementSchema("txpoc_ab12_c"))
		})

		t.Run("63 バイトちょうどの名前を受け付ける", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateMeasurementSchema("txpoc_"+strings.Repeat("a", maxIdentifierBytes-len("txpoc_"))))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, schema := range map[string]string{
			"空":           "",
			"public":      "public",
			"接頭辞がない":      "poc_ab",
			"大文字を含む":      "txpoc_AB",
			"区切りの記号を含む":   "txpoc_a,public",
			"64 バイト以上":    "txpoc_" + strings.Repeat("a", maxIdentifierBytes-len("txpoc_")+1),
			"接頭辞だけで中身がない": "txpoc_",
		} {
			t.Run(name+"の名前を拒む", func(t *testing.T) {
				t.Parallel()
				assert.True(t, xerrors.Is(validateMeasurementSchema(schema), ErrInvalidMeasurementSchema))
			})
		}
	})
}

func Test_verifySearchPath(t *testing.T) {
	t.Parallel()

	acquireConn := func(t *testing.T) *pgx.Conn {
		t.Helper()
		drv, ok := sharedTestDriver(t).(*dbDriver)
		require.True(t, ok)
		c, err := drv.pool.Acquire(context.Background())
		require.NoError(t, err)
		t.Cleanup(c.Release)
		return c.Conn()
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実効の検索経路が指定の 1 要素と一致すれば受け入れる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, verifySearchPath("public")(context.Background(), acquireConn(t)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実効の検索経路が指定と違えば拒む", func(t *testing.T) {
			t.Parallel()
			err := verifySearchPath("txpoc_missing")(context.Background(), acquireConn(t))
			assert.True(t, xerrors.Is(err, ErrUnexpectedSearchPath))
		})

		t.Run("検索経路を読めなければ拒む", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			err := verifySearchPath("public")(ctx, acquireConn(t))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to read effective search path")
		})
	})
}

func Test_openPool(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解析済みの設定から pool を作り疎通を確かめる", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, dbConnCfg := newMeasurementConfigs(t)
			poolCfg, err := measuredPoolConfig(dbCfg, osCfg, MeasurementOptions{Schema: "txpoc_unused"})
			require.NoError(t, err)
			poolCfg.AfterConnect = nil

			db, err := openPool(poolCfg, dbCfg, dbConnCfg, nil)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			require.NoError(t, db.Ping(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("疎通に失敗すると pool を閉じてエラーを返す", func(t *testing.T) {
			t.Parallel()

			dbCfg, osCfg, dbConnCfg := newMeasurementConfigs(t, func(in *config.Loader) {
				in.Database.Name = "nonexistentdb"
			})
			poolCfg, err := measuredPoolConfig(dbCfg, osCfg, MeasurementOptions{Schema: "txpoc_unused"})
			require.NoError(t, err)

			db, err := openPool(poolCfg, dbCfg, dbConnCfg, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to ping DB")
			assert.Nil(t, db)
		})
	})
}

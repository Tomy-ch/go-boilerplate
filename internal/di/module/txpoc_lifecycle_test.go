package module

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

type stopLog struct {
	mu    sync.Mutex
	steps []string
}

func (l *stopLog) add(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, step)
}

func (l *stopLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.steps...)
}

type txpocLifecycle struct {
	mgr      *txpoc.Manager
	measured driver.DatabaseDriver
	sqlDB    *sql.DB
}

func newTxpocLifecycleApp(t *testing.T, log *stopLog) (*fx.App, *txpocLifecycle) {
	t.Helper()
	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	dbCfg.SetDatabaseHost(t, "localhost")
	osCfg, connCfg := config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg)

	adminDB, err := driver.NewDB(dbCfg, osCfg, connCfg)
	require.NoError(t, err)
	schema, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	require.NoError(t, txpoc.CreateIsolatedSchema(context.Background(), adminDB, schema, txpoc.CoreTables))
	t.Cleanup(func() {
		require.NoError(t, txpoc.DropIsolatedSchema(context.Background(), adminDB, schema))
		_ = adminDB.Close()
	})

	var got txpocLifecycle
	app := fx.New(
		fx.NopLogger,
		fx.Provide(func(lc fx.Lifecycle) (driver.DatabaseDriver, error) {
			d, err := driver.NewMeasuredDB(dbCfg, osCfg, connCfg, driver.MeasurementOptions{Schema: schema, ApplicationName: schema})
			if err != nil {
				return nil, err
			}
			lc.Append(fx.StopHook(func() error {
				log.add("pool-close")
				return d.Close()
			}))
			return d, nil
		}),
		fx.Provide(func(lc fx.Lifecycle, d driver.DatabaseDriver) (*sql.DB, error) {
			db, err := driver.OpenSharedSQLDB(d)
			if err != nil {
				return nil, err
			}
			lc.Append(fx.StopHook(func() error {
				log.add("sqldb-close")
				return db.Close()
			}))
			return db, nil
		}),
		fx.Provide(func(lc fx.Lifecycle, db *sql.DB, d driver.DatabaseDriver) *txpoc.Manager {
			m := txpoc.NewManager(db, txpoc.Options{
				MaxAttempts: 1, Sleeper: txpocSleeper{},
				CommitTimeout: 500 * time.Millisecond, CleanupTimeout: 500 * time.Millisecond,
			})
			lc.Append(fx.StopHook(func(ctx context.Context) error {
				log.add("stop-accepting")
				err := m.Close(ctx)
				log.add("running-finished")
				if d.Stats().AcquiredConns() == 0 {
					log.add("conns-returned")
				}
				return err
			}))
			return m
		}),
		fx.Populate(&got.mgr, &got.measured, &got.sqlDB),
	)
	require.NoError(t, app.Err())
	return app, &got
}

func recordTxpocLifecycle(t *testing.T, caseID string, observed map[string]any) {
	t.Helper()
	dir := os.Getenv("TXPOC_EVIDENCE_DIR")
	if dir == "" {
		return
	}
	raw, err := json.Marshal(map[string]any{"caseId": caseID, "testName": t.Name(), "observed": observed})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, caseID+".json"), raw, 0o600))
}

func TestTxPoCLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("L-01 接続を専有したまま停止すると、受付の停止から pool を閉じるまでを順に終える", func(t *testing.T) {
			t.Parallel()
			log := &stopLog{}
			app, got := newTxpocLifecycleApp(t, log)
			require.NoError(t, app.Start(context.Background()))

			holding, release := make(chan struct{}), make(chan struct{})
			doErr := make(chan error, 1)
			go func() {
				doErr <- got.mgr.Do(context.Background(), func(ctx context.Context) error {
					tx, _ := txpoc.TxFromContext(ctx)
					if _, err := tx.ExecContext(ctx, "SELECT 1"); err != nil {
						return err
					}
					close(holding)
					<-release
					return nil
				})
			}()
			<-holding
			require.Equal(t, int32(1), got.measured.Stats().AcquiredConns())

			stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			stopped := make(chan error, 1)
			start := time.Now()
			go func() { stopped <- app.Stop(stopCtx) }()
			time.AfterFunc(200*time.Millisecond, func() { close(release) })

			require.NoError(t, <-doErr)
			require.NoError(t, <-stopped)
			elapsed := time.Since(start)
			log.add("di-stopped")

			assert.Equal(t, []string{"stop-accepting", "running-finished", "conns-returned", "sqldb-close", "pool-close", "di-stopped"}, log.snapshot())
			assert.Less(t, elapsed, 500*time.Millisecond+time.Second)
			recordTxpocLifecycle(t, "L-01", map[string]any{"durationsMs": elapsed.Milliseconds(), "orderMatches": true})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("L-02 停止の後の Do はすぐにエラーを返す", func(t *testing.T) {
			t.Parallel()
			app, got := newTxpocLifecycleApp(t, &stopLog{})
			require.NoError(t, app.Start(context.Background()))
			require.NoError(t, app.Stop(context.Background()))

			start := time.Now()
			err := got.mgr.Do(context.Background(), func(context.Context) error { return nil })

			require.ErrorIs(t, err, txpoc.ErrManagerClosed)
			assert.Less(t, time.Since(start), 100*time.Millisecond)
			recordTxpocLifecycle(t, "L-02", map[string]any{"returnsErrorImmediately": true})
		})
	})
}

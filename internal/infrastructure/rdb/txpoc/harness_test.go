package txpoc_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/backoff"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

const (
	testCommitTimeout  = 500 * time.Millisecond
	testCleanupTimeout = 500 * time.Millisecond
	returnTolerance    = time.Second
	evidenceDirEnv     = "TXPOC_EVIDENCE_DIR"
)

var (
	adminOnce sync.Once
	adminDB   driver.DatabaseDriver
	adminErr  error
)

type sleeper struct{}

func (sleeper) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func testConfigs(t *testing.T) (*config.DatabaseConfig, *config.OperatingSystemConfig, *config.DBConnectionConfig) {
	t.Helper()
	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	dbCfg.SetDatabaseHost(t, "localhost")
	return dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg)
}

func admin(t *testing.T) driver.DatabaseDriver {
	t.Helper()
	adminOnce.Do(func() {
		dbCfg, osCfg, connCfg := testConfigs(t)
		adminDB, adminErr = driver.NewDB(dbCfg, osCfg, connCfg)
	})
	require.NoError(t, adminErr)
	return adminDB
}

type envOptions struct {
	maxAttempts    int
	commitTimeout  time.Duration
	cleanupTimeout time.Duration
	txOptions      *sql.TxOptions
	maxConns       int32
}

type pocEnv struct {
	schema   string
	relay    *txpoc.Relay
	measured driver.DatabaseDriver
	sqlDB    *sql.DB
	mgr      *txpoc.Manager
}

func newPocEnv(t *testing.T, opts envOptions) *pocEnv {
	t.Helper()
	ctx := context.Background()

	schema, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	require.NoError(t, txpoc.CreateIsolatedSchema(ctx, admin(t), schema, txpoc.CoreTables))
	t.Cleanup(func() {
		require.NoError(t, txpoc.DropIsolatedSchema(context.Background(), admin(t), schema))
	})

	dbCfg, osCfg, connCfg := testConfigs(t)
	if opts.maxConns > 0 {
		connCfg.SetMaxConns(t, opts.maxConns)
	}

	relay, err := txpoc.StartRelay(ctx, net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())))
	require.NoError(t, err)

	measured, err := driver.NewMeasuredDB(dbCfg, osCfg, connCfg, driver.MeasurementOptions{
		Schema: schema, ApplicationName: schema, RelayAddr: relay.Addr(),
	})
	require.NoError(t, err)

	sqlDB, err := driver.OpenSharedSQLDB(measured)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = sqlDB.Close()
		_ = measured.Close()
		_ = relay.Close()
	})

	if opts.maxAttempts == 0 {
		opts.maxAttempts = 3
	}
	if opts.commitTimeout == 0 {
		opts.commitTimeout = testCommitTimeout
	}
	if opts.cleanupTimeout == 0 {
		opts.cleanupTimeout = testCleanupTimeout
	}

	mgr := txpoc.NewManager(sqlDB, txpoc.Options{
		MaxAttempts:    opts.maxAttempts,
		Backoff:        backoff.Exponential{Initial: 5 * time.Millisecond, Max: 50 * time.Millisecond, Multiplier: 2},
		Sleeper:        sleeper{},
		CommitTimeout:  opts.commitTimeout,
		CleanupTimeout: opts.cleanupTimeout,
		BeginTxOptions: opts.txOptions,
	})

	return &pocEnv{schema: schema, relay: relay, measured: measured, sqlDB: sqlDB, mgr: mgr}
}

func (e *pocEnv) table(name string) string {
	return pgx.Identifier{e.schema, name}.Sanitize()
}

func (e *pocEnv) resetRelayBaseline() txpoc.RelayCounts {
	return e.relay.Counts()
}

func (e *pocEnv) outboxRows(t *testing.T, aggregateID string) int {
	t.Helper()
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(),
		"SELECT count(*) FROM "+e.table("outbox")+" WHERE aggregate_id = $1", aggregateID).Scan(&n))
	return n
}

func (e *pocEnv) idempotencyRows(t *testing.T, key string) int {
	t.Helper()
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(),
		"SELECT count(*) FROM "+e.table("idempotency_keys")+" WHERE idempotency_key = $1", key).Scan(&n))
	return n
}

func (e *pocEnv) acquiredConns() int32 {
	return e.measured.Stats().AcquiredConns()
}

func txOf(t *testing.T, ctx context.Context) *sql.Tx {
	t.Helper()
	tx, ok := txpoc.TxFromContext(ctx)
	require.True(t, ok)
	return tx
}

func insertOutbox(ctx context.Context, tx *sql.Tx, aggregateID string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO outbox (aggregate_type, aggregate_id, event_type, payload) VALUES ('txpoc', $1, 'txpoc.v1', '{}')`,
		aggregateID)
	return err
}

func insertIdempotencyKey(ctx context.Context, tx *sql.Tx, key string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO idempotency_keys (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)
		 VALUES ('txpoc', $1, 'POST', '/txpoc', '\x00', 'claimed', now() + interval '1 hour')`, key)
	return err
}

func raise(ctx context.Context, tx *sql.Tx, sqlstate string) error {
	_, err := tx.ExecContext(ctx, "DO $$ BEGIN RAISE EXCEPTION 'txpoc injected' USING ERRCODE = '"+sqlstate+"'; END $$")
	return err
}

func uniqueKey(t *testing.T) string {
	t.Helper()
	name, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	return name
}

func recordEvidence(t *testing.T, caseID string, observed map[string]any) {
	t.Helper()
	dir := os.Getenv(evidenceDirEnv)
	if dir == "" {
		return
	}
	raw, err := json.Marshal(map[string]any{"caseId": caseID, "testName": t.Name(), "observed": observed})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, caseID+".json"), raw, 0o600))
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s に到達しなかった", what)
	}
}

const (
	commandBegin    = txpoc.CommandBegin
	commandCommit   = txpoc.CommandCommit
	commandRollback = txpoc.CommandRollback
	actionDrop      = txpoc.ActionDrop
)

func newDirective() *txpoc.Directive {
	return &txpoc.Directive{
		Action:    txpoc.ActionHoldResponse,
		Reached:   make(chan struct{}),
		Release:   make(chan struct{}),
		Delivered: make(chan struct{}),
	}
}

func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

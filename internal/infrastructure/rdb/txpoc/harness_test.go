package txpoc_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"flag"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/metrics"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otestkit "go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/backoff"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

const (
	testCommitTimeout  = 500 * time.Millisecond
	testCleanupTimeout = 500 * time.Millisecond
	returnTolerance    = time.Second
)

const (
	commandBegin    = pgrelay.CommandBegin
	commandCommit   = pgrelay.CommandCommit
	commandRollback = pgrelay.CommandRollback
	actionDrop      = pgrelay.ActionDrop
)

var (
	adminOnce sync.Once
	adminDB   driver.DatabaseDriver
	errAdmin  error
	errNoTx   = xerrors.New("no tx in context")
)

var tracedByProduction = flag.Bool("txpoc.production-tracer", false, "attach the production tracer to the measured connections")

type sleeper struct{}

type envOptions struct {
	maxAttempts    int
	commitTimeout  time.Duration
	cleanupTimeout time.Duration
	txOptions      *sql.TxOptions
	maxConns       int32
}

type pocEnv struct {
	admin    driver.DatabaseDriver
	schema   string
	relay    *pgrelay.Relay
	measured driver.DatabaseDriver
	sqlDB    *sql.DB
	mgr      *txpoc.Manager
}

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

func testConfigs(
	t *testing.T, edits ...func(*config.Loader),
) (config.DatabaseConfig, config.OperatingSystemConfig, config.DBConnectionConfig) {
	t.Helper()
	edits = append([]func(*config.Loader){
		func(in *config.Loader) { in.Database.Host = "localhost" },
	}, edits...)
	cfg := config.MockConfigForTest(t, edits...)
	return config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg)
}

func admin(t *testing.T) driver.DatabaseDriver {
	t.Helper()
	adminOnce.Do(func() {
		dbCfg, osCfg, connCfg := testConfigs(t)
		adminDB, errAdmin = driver.NewDB(dbCfg, osCfg, connCfg)
	})
	require.NoError(t, errAdmin)
	return adminDB
}

func newProductionTracer(t *testing.T) pgx.QueryTracer {
	t.Helper()
	spans, meters := otestkit.NewSpanRecorder(t), otestkit.NewMetricRecorder(t)
	cfg := config.MockConfigForTest(t)
	return driver.NewQueryTracer(
		config.NewDatabaseConfig(cfg), config.NewObservabilityConfig(cfg),
		observability.NewPgxTracer(spans.TracerProvider(), meters.MeterProvider()),
		metrics.NewQueryRecorder(prometheus.NewRegistry()), logging.NewTestLogger(t), logging.NewTestLogFieldBuilder(t),
	)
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

	dbCfg, osCfg, connCfg := testConfigs(t, func(in *config.Loader) {
		if opts.maxConns > 0 {
			in.DBConnection.MaxConns = opts.maxConns
		}
	})

	relay, err := pgrelay.StartRelay(ctx, net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())))
	require.NoError(t, err)

	var tracer pgx.QueryTracer
	if *tracedByProduction {
		tracer = newProductionTracer(t)
	}

	measured, err := driver.NewMeasuredDB(dbCfg, osCfg, connCfg, driver.MeasurementOptions{
		Schema: schema, ApplicationName: schema, RelayAddr: relay.Addr(),
		Tracer: tracer,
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

	return &pocEnv{admin: admin(t), schema: schema, relay: relay, measured: measured, sqlDB: sqlDB, mgr: mgr}
}

func (e *pocEnv) table(name string) string {
	return pgx.Identifier{e.schema, name}.Sanitize()
}

func (e *pocEnv) outboxRows(t *testing.T, aggregateID string) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT count(*) FROM "+e.table("outbox")+" WHERE aggregate_id = $1", aggregateID).Scan(&n))
	return n
}

func (e *pocEnv) idempotencyRows(t *testing.T, key string) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT count(*) FROM "+e.table("idempotency_keys")+" WHERE idempotency_key = $1", key).Scan(&n))
	return n
}

func (e *pocEnv) acquiredConns() int32 {
	return e.measured.Stats().AcquiredConns()
}

func txOf(t *testing.T, ctx context.Context) *sql.Tx {
	t.Helper()
	tx, err := ctxTx(ctx)
	require.NoError(t, err)
	return tx
}

func ctxTx(ctx context.Context) (*sql.Tx, error) {
	tx, ok := txpoc.TxFromContext(ctx)
	if !ok {
		return nil, errNoTx
	}
	return tx, nil
}

func insertOutboxInTx(ctx context.Context, aggregateID string) error {
	tx, err := ctxTx(ctx)
	if err != nil {
		return err
	}
	return insertOutbox(ctx, tx, aggregateID)
}

func execInTx(ctx context.Context, query string) error {
	tx, err := ctxTx(ctx)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, query)
	return err
}

func insertOutbox(ctx context.Context, tx *sql.Tx, aggregateID string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO outbox (aggregate_type, aggregate_id, event_type, payload, delivery_channel) VALUES ('txpoc', $1, 'txpoc.v1', '{}', 'http')`,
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
	txpoc.WriteEvidence(t, caseID, observed)
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s に到達しなかった", what)
	}
}

func newDirective() *pgrelay.Directive {
	return &pgrelay.Directive{
		Action:    pgrelay.ActionHoldResponse,
		Reached:   make(chan struct{}),
		Held:      make(chan struct{}),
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

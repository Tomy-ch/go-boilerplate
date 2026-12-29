// Package live_test は、SQL の監査を、製品の Manager と実際の DB で確かめます。
package live_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"net"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/sqlaudit"
	rdbtestkit "go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/tx"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var (
	errNoTx = xerrors.New("no tx in context")

	evidenceDir = flag.String("sqlaudit.evidence-dir", "", "directory to write raw SQL audit evidence into")
)

type envOptions struct {
	tables       []string
	maxConns     int32
	tracer       pgx.QueryTracer
	statementLog pgconn.NoticeHandler
	quiet        bool
}

type countingSleeper struct {
	inner clock.Sleeper
	waits atomic.Int64
}

type liveEnv struct {
	quiet    bool
	admin    driver.DatabaseDriver
	schema   string
	isolated rdbtestkit.IsolatedSchema
	relay    *pgrelay.Relay
	measured driver.DatabaseDriver
	sqlDB    *sql.DB
	mgr      tx.Manager
	sleeper  *countingSleeper
}

func (s *countingSleeper) Sleep(ctx context.Context, d time.Duration) error {
	s.waits.Add(1)
	return s.inner.Sleep(ctx, d)
}

func newLiveEnv(t *testing.T, opts envOptions) *liveEnv {
	t.Helper()

	if len(opts.tables) == 0 {
		opts.tables = []string{"idempotency_keys", "outbox"}
	}
	isolated := rdbtestkit.NewIsolatedSchema(t, opts.tables...)
	schema := isolated.Name()
	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		if opts.maxConns > 0 {
			in.DBConnection.MaxConns = opts.maxConns
		}
	})
	dbCfg := config.NewDatabaseConfig(cfg)
	relay, err := pgrelay.StartRelay(context.Background(), net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })

	if opts.quiet && opts.statementLog == nil {
		opts.statementLog = func(*pgconn.PgConn, *pgconn.Notice) {}
	}
	measured, err := driver.NewMeasuredDB(
		dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg),
		driver.MeasurementOptions{
			Schema: schema, ApplicationName: schema, RelayAddr: relay.Addr(),
			Tracer: opts.tracer, StatementLog: opts.statementLog,
		},
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = measured.Close() })
	sqlDB, err := driver.OpenSharedSQLDB(measured)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	waits := &countingSleeper{inner: system.NewSleeper()}
	return &liveEnv{
		quiet: opts.quiet, admin: rdbtestkit.NewTestDB(t), schema: schema, isolated: isolated, relay: relay,
		measured: measured, sqlDB: sqlDB, sleeper: waits,
		mgr: driver.NewTransactionManager(
			measured, dbCfg, logging.NewTestLogger(t), sqlaudit.AttemptSleeper{Inner: waits},
		),
	}
}

func (e *liveEnv) table(name string) string {
	return pgx.Identifier{e.schema, name}.Sanitize()
}

func (e *liveEnv) outboxRows(t *testing.T, aggregateID string) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT count(*) FROM "+e.table("outbox")+" WHERE aggregate_id = $1", aggregateID).Scan(&n))
	return n
}

func (e *liveEnv) idempotencyRows(t *testing.T, key string) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT count(*) FROM "+e.table("idempotency_keys")+" WHERE idempotency_key = $1", key).Scan(&n))
	return n
}

func (e *liveEnv) sleepingBackend(t *testing.T) bool {
	t.Helper()
	var sleeping bool
	err := e.admin.QueryRow(context.Background(),
		"SELECT EXISTS (SELECT FROM pg_stat_activity WHERE application_name = $1 AND state = 'active' AND query LIKE 'SELECT pg_sleep%')",
		e.schema).Scan(&sleeping)
	require.NoError(t, err)
	return sleeping
}

func (e *liveEnv) installDeferredFailure(t *testing.T, sqlstate string) {
	t.Helper()
	for _, s := range []string{
		"CREATE FUNCTION " + e.table("audit_deferred_fail") + "() RETURNS trigger LANGUAGE plpgsql AS " +
			"$$ BEGIN RAISE EXCEPTION 'sqlaudit deferred' USING ERRCODE = '" + sqlstate + "'; END $$",
		"CREATE TABLE " + e.table("commit_probe") + " (id int)",
		"CREATE CONSTRAINT TRIGGER audit_deferred_fail AFTER INSERT ON " + e.table("commit_probe") +
			" DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION " + e.table("audit_deferred_fail") + "()",
	} {
		_, err := e.admin.Exec(context.Background(), s)
		require.NoError(t, err)
	}
}

// gormTx は、ctx の tx に載った *gorm.DB を返します。tx が無ければ、pool の接続へ流さずに失敗します。
func (e *liveEnv) gormTx(ctx context.Context) (*gorm.DB, error) {
	db := driver.Gorm(ctx, e.measured)
	if _, ok := db.Statement.ConnPool.(*sql.Tx); !ok {
		return nil, errNoTx
	}
	return db, nil
}

func (e *liveEnv) ctxTx(ctx context.Context) (*sql.Tx, error) {
	sqlTx, ok := driver.Gorm(ctx, e.measured).Statement.ConnPool.(*sql.Tx)
	if !ok {
		return nil, errNoTx
	}
	return sqlTx, nil
}

func (e *liveEnv) txOf(t *testing.T, ctx context.Context) *sql.Tx {
	t.Helper()
	sqlTx, err := e.ctxTx(ctx)
	require.NoError(t, err)
	return sqlTx
}

func (e *liveEnv) execInTx(ctx context.Context, query string) error {
	sqlTx, err := e.ctxTx(ctx)
	if err != nil {
		return err
	}
	_, err = sqlTx.ExecContext(ctx, query)
	return err
}

func (e *liveEnv) insertOutboxInTx(ctx context.Context, aggregateID string) error {
	sqlTx, err := e.ctxTx(ctx)
	if err != nil {
		return err
	}
	_, err = sqlTx.ExecContext(
		ctx,
		`INSERT INTO outbox (aggregate_type, aggregate_id, event_type, payload, delivery_channel) VALUES ('sqlaudit', $1, 'sqlaudit.v1', '{}', 'http')`,
		aggregateID,
	)
	return err
}

func (e *liveEnv) insertOutboxByGORM(ctx context.Context, aggregateID string) error {
	db, err := e.gormTx(ctx)
	if err != nil {
		return err
	}
	o := query.Use(db).Outbox
	return o.WithContext(ctx).
		Omit(o.MessageID, o.CreatedAt, o.NextAttemptAt).
		Returning(nil, "id", "message_id", "created_at", "next_attempt_at").
		Create(&model.Outbox{
			AggregateType: "sqlaudit", AggregateID: aggregateID, EventType: "sqlaudit.v1",
			Payload: "{}", Headers: "{}", Status: "pending", DeliveryChannel: "http",
		})
}

func insertIdempotencyKey(ctx context.Context, sqlTx *sql.Tx, key string) error {
	_, err := sqlTx.ExecContext(ctx,
		`INSERT INTO idempotency_keys (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)
		 VALUES ('sqlaudit', $1, 'POST', '/sqlaudit', '\x00', 'claimed', now() + interval '1 hour')`, key)
	return err
}

func raise(ctx context.Context, sqlTx *sql.Tx, sqlstate string) error {
	_, err := sqlTx.ExecContext(ctx, "DO $$ BEGIN RAISE EXCEPTION 'sqlaudit injected' USING ERRCODE = '"+sqlstate+"'; END $$")
	return err
}

func uniqueKey(t *testing.T) string {
	t.Helper()
	return newID(t).String()
}

func newID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

func recordEvidence(t *testing.T, caseID string, observed map[string]any) {
	t.Helper()
	if *evidenceDir == "" {
		return
	}
	b, err := json.Marshal(map[string]any{"caseId": caseID, "testName": t.Name(), "observed": observed})
	require.NoError(t, err)
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(*evidenceDir, caseID+".json"), b, 0o600))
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

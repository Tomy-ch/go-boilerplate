package module

import (
	"context"
	"crypto/rand"
	"flag"
	"net"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/error/response"
	controllerworker "go-boilerplate/internal/controller/worker"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/evidence"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	bw "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/internal/usecase/boundary/worker/testkit"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var txpocEvidenceDir = flag.String("txpoc.evidence-dir", "", "directory to write raw PoC evidence into")

type txpocSleeper struct{}

type txpocHandler func(context.Context, bw.Message) error

type txpocWorker struct {
	cons    bw.Consumer
	handler bw.Handler
}

type txpocAdapterEnv struct {
	relay *pgrelay.Relay
	mgr   *txpoc.Manager
}

type adapterObservation struct {
	attempts    int64
	outcome     bool
	httpStatus  int
	nacked      bool
	nackBackoff bool
	acked       bool
}

func (txpocSleeper) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h txpocHandler) Handle(ctx context.Context, m bw.Message) error { return h(ctx, m) }

func (w txpocWorker) Name() string { return "txpoc" }

func (w txpocWorker) Consumer() bw.Consumer { return w.cons }

func (w txpocWorker) Handler() bw.Handler { return w.handler }

func (w txpocWorker) FailureHandler() bw.FailureHandler { return nil }

func newTxpocAdapterEnv(t *testing.T) *txpocAdapterEnv {
	t.Helper()
	ctx := context.Background()
	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
	dbCfg := config.NewDatabaseConfig(cfg)
	osCfg, connCfg := config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg)

	adminDB, err := driver.NewDB(dbCfg, osCfg, connCfg)
	require.NoError(t, err)
	schema, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	require.NoError(t, txpoc.CreateIsolatedSchema(ctx, adminDB, schema, txpoc.CoreTables))
	t.Cleanup(func() {
		require.NoError(t, txpoc.DropIsolatedSchema(context.Background(), adminDB, schema))
		_ = adminDB.Close()
	})

	relay, err := pgrelay.StartRelay(ctx, net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())))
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

	return &txpocAdapterEnv{relay: relay, mgr: txpoc.NewManager(sqlDB, txpoc.Options{
		MaxAttempts: 3, Sleeper: txpocSleeper{},
		CommitTimeout: 500 * time.Millisecond, CleanupTimeout: 500 * time.Millisecond,
	})}
}

func txpocInsert(ctx context.Context) error {
	tx, _ := txpoc.TxFromContext(ctx)
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO outbox (aggregate_type, aggregate_id, event_type, payload, delivery_channel) VALUES ('txpoc', 'adapter', 'txpoc.v1', '{}', 'http')`,
	)
	return err
}

func txpocRaise(ctx context.Context, code string) error {
	tx, _ := txpoc.TxFromContext(ctx)
	_, err := tx.ExecContext(ctx, "DO $$ BEGIN RAISE EXCEPTION 'txpoc' USING ERRCODE = '"+code+"'; END $$")
	return err
}

func observeAdapters(t *testing.T, env *txpocAdapterEnv, err error) adapterObservation {
	t.Helper()
	obs := adapterObservation{
		attempts:   env.mgr.Counters().Attempts,
		outcome:    xerrors.Is(err, apperror.ErrOutcomeUnknown),
		httpStatus: response.NewHTTPErrorFromAppError(err).HTTPStatus,
	}

	f := testkit.NewFake()
	f.Enqueue(bw.Message{ID: "m"})
	w := txpocWorker{cons: f, handler: txpocHandler(func(context.Context, bw.Message) error { return err })}
	eng, nerr := controllerworker.New([]bw.Worker{w},
		controllerworker.Settings{Concurrency: 1, MaxInFlight: 1, BatchSize: 1, DrainTimeout: time.Second},
		observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), logging.NewTestLogger(t))
	require.NoError(t, nerr)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- eng.Run(ctx, w.Name()) }()
	assert.Eventually(t, func() bool {
		return len(f.NackedIDs())+len(f.AckedIDs()) > 0
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)

	obs.nacked = len(f.NackedIDs()) > 0
	obs.nackBackoff = f.NackBackoffApplied("m")
	obs.acked = len(f.AckedIDs()) > 0
	return obs
}

func recordTxpocAdapter(t *testing.T, caseID string, obs adapterObservation) {
	t.Helper()
	writeTxpocEvidence(t, caseID, map[string]any{
		"attempt": obs.attempts, "outcomeUnknown": obs.outcome, "httpStatus": obs.httpStatus,
		"workerNacked": obs.nacked, "workerNackWithBackoff": obs.nackBackoff, "workerAcked": obs.acked,
	})
}

func writeTxpocEvidence(t *testing.T, caseID string, observed map[string]any) {
	t.Helper()
	if *txpocEvidenceDir == "" {
		return
	}
	require.NoError(t, evidence.Write(pkgfs.OS{}, *txpocEvidenceDir, evidence.Raw{CaseID: caseID, TestName: t.Name(), Observed: observed}))
}

func TestTxPoCAdapter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A-01 COMMIT を破棄して切断した結果不明は、再試行せず正規化にも戻さずに上位層へ届く", func(t *testing.T) {
			t.Parallel()
			env := newTxpocAdapterEnv(t)
			env.relay.Expect(pgrelay.CommandCommit, &pgrelay.Directive{Action: pgrelay.ActionDrop})

			err := env.mgr.Do(context.Background(), txpocInsert)

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			obs := observeAdapters(t, env, err)
			assert.Equal(t, int64(1), obs.attempts)
			assert.False(t, apperror.IsAppError(err))
			recordTxpocAdapter(t, "A-01", obs)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A-02 fn の中の 40001 が上限に達したときの各アダプターの扱いを記録する", func(t *testing.T) {
			t.Parallel()
			env := newTxpocAdapterEnv(t)
			err := env.mgr.Do(context.Background(), func(ctx context.Context) error { return txpocRaise(ctx, "40001") })
			require.Error(t, err)
			recordTxpocAdapter(t, "A-02", observeAdapters(t, env, err))
		})

		t.Run("A-03 fn の中の 23505 の各アダプターの扱いを記録する", func(t *testing.T) {
			t.Parallel()
			env := newTxpocAdapterEnv(t)
			err := env.mgr.Do(context.Background(), func(ctx context.Context) error { return txpocRaise(ctx, "23505") })
			require.Error(t, err)
			recordTxpocAdapter(t, "A-03", observeAdapters(t, env, err))
		})

		t.Run("A-04 要求のキャンセルの各アダプターの扱いを記録する", func(t *testing.T) {
			t.Parallel()
			env := newTxpocAdapterEnv(t)
			ctx, cancel := context.WithCancel(context.Background())
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				cancel()
				return nil
			})
			require.Error(t, err)
			recordTxpocAdapter(t, "A-04", observeAdapters(t, env, err))
		})

		t.Run("A-05 期限切れの各アダプターの扱いを記録する", func(t *testing.T) {
			t.Parallel()
			env := newTxpocAdapterEnv(t)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				tx, _ := txpoc.TxFromContext(ctx)
				_, err := tx.ExecContext(ctx, "SELECT pg_sleep(5)")
				return err
			})
			require.Error(t, err)
			recordTxpocAdapter(t, "A-05", observeAdapters(t, env, err))
		})
	})
}

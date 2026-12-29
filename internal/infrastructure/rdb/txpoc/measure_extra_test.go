package txpoc_test

import (
	"context"
	sqldriver "database/sql/driver"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/backoff"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type acquireCounter struct{ acquires atomic.Int32 }

func (e *pocEnv) backendAlive(ctx context.Context, t *testing.T, pid int32) bool {
	t.Helper()
	var one int
	err := e.admin.QueryRow(ctx, "SELECT 1 FROM pg_stat_activity WHERE pid = $1", pid).Scan(&one)
	if xerrors.Is(err, pgx.ErrNoRows) {
		return false
	}
	require.NoError(t, err)
	return true
}

func (e *pocEnv) sleepingBackend(t *testing.T) (int32, bool) {
	t.Helper()
	var pid int32
	err := e.admin.QueryRow(context.Background(),
		"SELECT pid FROM pg_stat_activity WHERE application_name = $1 AND state = 'active' AND query LIKE 'SELECT pg_sleep%'",
		e.schema).Scan(&pid)
	if xerrors.Is(err, pgx.ErrNoRows) {
		return 0, false
	}
	require.NoError(t, err)
	return pid, true
}

func backendPID(ctx context.Context, pid *int32) error {
	tx, err := ctxTx(ctx)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(pid)
}

func TestTxPoCCancelEdges(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("C-0b BEGIN の応答を渡す直前のキャンセルでは業務の文へ進まない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			d := newDirective()
			env.relay.Expect(commandBegin, d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reached atomic.Int32

			done := make(chan error, 1)
			go func() {
				done <- env.mgr.Do(ctx, func(context.Context) error {
					reached.Add(1)
					return nil
				})
			}()
			waitClosed(t, d.Reached, "BEGIN")
			cancel()
			close(d.Release)

			require.ErrorIs(t, <-done, apperror.ErrCanceled)
			assert.Equal(t, int32(0), reached.Load())
			assert.Equal(t, 0, env.relay.Counts().Commit)
			recordEvidence(t, "C-0b", map[string]any{"reached": reached.Load()})
		})

		t.Run("C-0c BEGIN の応答を渡した直後のキャンセルでも業務の途中で tx は捨てられない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			d := newDirective()
			env.relay.Expect(commandBegin, d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reached atomic.Int32
			var stmtErr atomic.Value

			done := make(chan error, 1)
			go func() {
				done <- env.mgr.Do(ctx, func(ctx context.Context) error {
					reached.Add(1)
					// 取り消しが届く前に業務の文と COMMIT が終わると、何も取り消されない。
					<-ctx.Done()
					err := insertOutboxInTx(ctx, key)
					if err != nil {
						stmtErr.Store(err)
					}
					return err
				})
			}()
			waitClosed(t, d.Reached, "BEGIN")
			close(d.Release)
			waitClosed(t, d.Delivered, "BEGIN の応答の受け渡し")
			cancel()

			err := <-done
			require.Error(t, err)
			if reached.Load() == 1 {
				assert.NotNil(t, stmtErr.Load())
			}
			assert.Equal(t, 0, env.relay.Counts().Commit)
			assert.Equal(t, 0, env.outboxRows(t, key))
			recordEvidence(t, "C-0c", map[string]any{"reached": reached.Load(), "cancelWon": reached.Load() == 0})
		})

		t.Run("C-1 実行中の文は要求のキャンセルで CancelRequest が届き止まる", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			done := make(chan error, 1)
			go func() {
				done <- env.mgr.Do(ctx, func(ctx context.Context) error {
					return execInTx(ctx, "SELECT pg_sleep(30)")
				})
			}()
			var pid int32
			require.Eventually(t, func() bool {
				var ok bool
				pid, ok = env.sleepingBackend(t)
				return ok
			}, 10*time.Second, 20*time.Millisecond)
			cancel()

			require.ErrorIs(t, <-done, apperror.ErrCanceled)
			assert.Eventually(t, func() bool { return env.relay.Counts().CancelRequests >= 1 }, 5*time.Second, 20*time.Millisecond)
			assert.Eventually(t, func() bool {
				_, sleeping := env.sleepingBackend(t)
				return !sleeping
			}, 5*time.Second, 20*time.Millisecond)
			recordEvidence(
				t,
				"C-1",
				map[string]any{"cancelRequestForwarded": env.relay.Counts().CancelRequests >= 1, "serverSleepStopped": true, "pid": pid},
			)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("C-3c2 COMMIT の転送前に接続を終了させられたら不明を返す", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			d := newDirective()
			d.Action = pgrelay.ActionHoldRequest
			env.relay.Expect(commandCommit, d)
			t.Cleanup(func() { closeOnce(d.Release) })
			var pid int32
			key := uniqueKey(t)

			done := make(chan error, 1)
			go func() {
				done <- env.mgr.Do(context.Background(), func(ctx context.Context) error {
					if err := backendPID(ctx, &pid); err != nil {
						return err
					}
					return insertOutboxInTx(ctx, key)
				})
			}()
			waitClosed(t, d.Reached, "COMMIT")
			var terminated bool
			require.NoError(t, admin(t).QueryRow(context.Background(), "SELECT pg_terminate_backend($1)", pid).Scan(&terminated))
			require.True(t, terminated)
			require.Eventually(t, func() bool {
				return !env.backendAlive(context.Background(), t, pid)
			}, 5*time.Second, 20*time.Millisecond)
			close(d.Release)

			require.ErrorIs(t, <-done, apperror.ErrOutcomeUnknown)
			recordEvidence(t, "C-3c2", map[string]any{"resultClass": "outcomeUnknown"})
		})

		t.Run("C-4b ROLLBACK が届かなければ tx は切断までサーバーに残る", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			d := newDirective()
			d.Action = pgrelay.ActionHoldRequest
			env.relay.Expect(commandRollback, d)
			t.Cleanup(func() { closeOnce(d.Release) })
			var pid int32
			errBusiness := xerrors.New("business")

			start := time.Now()
			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				if err := backendPID(ctx, &pid); err != nil {
					return err
				}
				return errBusiness
			})
			elapsed := time.Since(start)

			require.ErrorIs(t, err, errBusiness)
			assert.Less(t, elapsed, testCleanupTimeout+returnTolerance)
			assert.Eventually(t, func() bool {
				return !env.backendAlive(context.Background(), t, pid)
			}, 20*time.Second, 50*time.Millisecond)
			recordEvidence(t, "C-4b", map[string]any{"durationsMs": elapsed.Milliseconds(), "goneAfterDisconnect": true})
		})

		t.Run("C-6 CancelRequest が届かないときの Manager の復帰とサーバーの文を記録する", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			env.relay.SetForwardCancelRequests(false)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			done := make(chan error, 1)
			go func() {
				done <- env.mgr.Do(ctx, func(ctx context.Context) error {
					return execInTx(ctx, "SELECT pg_sleep(3)")
				})
			}()
			require.Eventually(t, func() bool {
				_, ok := env.sleepingBackend(t)
				return ok
			}, 10*time.Second, 20*time.Millisecond)
			start := time.Now()
			cancel()
			err := <-done
			returned := time.Since(start)
			_, stillSleeping := env.sleepingBackend(t)

			require.Error(t, err)
			recordEvidence(t, "C-6", map[string]any{
				"durationsMs": returned.Milliseconds(), "serverStatementStillRunning": stillSleeping,
				"cancelRequests": env.relay.Counts().CancelRequests,
			})
		})
	})
}

func (a *acquireCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (a *acquireCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (a *acquireCounter) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	a.acquires.Add(1)
	return ctx
}

func (a *acquireCounter) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {
}

func TestTxPoCPoolEdges(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("P-03 監視接続は測定用の pool の占有に数えない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			var one int
			require.NoError(t, admin(t).QueryRow(context.Background(), "SELECT 1").Scan(&one))
			assert.Equal(t, int32(0), env.acquiredConns())
			recordEvidence(t, "P-03", map[string]any{"monitorNotCountedInAcquired": true})
		})

		t.Run("P-04 DB.Conn の ErrBadConn による取り直しは Manager の試行を増やさない", func(t *testing.T) {
			t.Parallel()
			dbCfg, osCfg, _ := testConfigs(t)
			poolCfg, err := pgxpool.ParseConfig(driver.DSNWithTimeZoneString(dbCfg, osCfg))
			require.NoError(t, err)
			counter := &acquireCounter{}
			poolCfg.ConnConfig.Tracer = counter
			var refused atomic.Bool
			poolCfg.PrepareConn = func(context.Context, *pgx.Conn) (bool, error) {
				if refused.CompareAndSwap(false, true) {
					return false, sqldriver.ErrBadConn
				}
				return true, nil
			}
			pool, err := pgxpool.NewWithConfig(context.Background(), poolCfg)
			require.NoError(t, err)
			sqlDB := stdlib.OpenDBFromPool(pool)
			t.Cleanup(func() {
				_ = sqlDB.Close()
				pool.Close()
			})
			mgr := txpoc.NewManager(sqlDB, txpoc.Options{
				MaxAttempts: 3, Backoff: backoff.Exponential{Initial: time.Millisecond, Max: time.Millisecond, Multiplier: 2},
				Sleeper: sleeper{}, CommitTimeout: testCommitTimeout, CleanupTimeout: testCleanupTimeout,
			})

			require.NoError(t, mgr.Do(context.Background(), func(context.Context) error { return nil }))

			assert.Equal(t, txpoc.Counters{Attempts: 1, ConnCalls: 1}, mgr.Counters())
			assert.GreaterOrEqual(t, counter.acquires.Load(), int32(2))
			recordEvidence(
				t,
				"P-04",
				map[string]any{"counts": map[string]any{"acquire": counter.acquires.Load()}, "attempt": mgr.Counters().Attempts},
			)
		})

		t.Run("P-07 試行の後は接続の占有が残らない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			for range 3 {
				require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
					return insertOutbox(ctx, txOf(t, ctx), uniqueKey(t))
				}))
			}
			assert.Equal(t, int32(0), env.acquiredConns())
			recordEvidence(t, "P-07", map[string]any{"acquiredConnsAfter": env.acquiredConns()})
		})

		t.Run("I-02 I-06 コアテーブルは専用スキーマに解決し、主キーと一意制約が働く", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			var ns string
			require.NoError(t, env.measured.QueryRow(context.Background(),
				"SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.oid = to_regclass('outbox')").Scan(&ns))
			assert.Equal(t, env.schema, ns)
			var pk int
			require.NoError(t, admin(t).QueryRow(context.Background(),
				"SELECT count(*) FROM pg_constraint WHERE conrelid = to_regclass($1) AND contype = 'p'", env.schema+".outbox").Scan(&pk))
			assert.Equal(t, 1, pk)
			recordEvidence(t, "I-02", map[string]any{"resolvesToDedicatedSchema": true})
			recordEvidence(t, "I-06", map[string]any{"primaryKeyPresent": pk == 1})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("P-05 閉じた専有接続での文は送られずに ErrBadConn になる", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			var sent []pgrelay.RelayEvent

			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				var pid int32
				if err := backendPID(ctx, &pid); err != nil {
					return err
				}
				if _, err := env.admin.Exec(context.WithoutCancel(ctx), "SELECT pg_terminate_backend($1)", pid); err != nil {
					return err
				}
				require.Eventually(t, func() bool {
					return !env.backendAlive(context.WithoutCancel(ctx), t, pid)
				}, 5*time.Second, 20*time.Millisecond)
				// 中継の記録は別の goroutine なので、1 つ目の文の記録が済んでから基準を取る。
				recorded := make(chan struct{})
				env.relay.Expect(pgrelay.CommandOther, &pgrelay.Directive{Action: pgrelay.ActionForward, Reached: recorded})
				_, _ = txOf(t, ctx).ExecContext(ctx, "SELECT 1")
				waitClosed(t, recorded, "1 つ目の文の記録")
				before := len(env.relay.Events())
				_, err := txOf(t, ctx).ExecContext(ctx, "SELECT 2")
				sent = env.relay.Events()[before:]
				return err
			})

			require.ErrorIs(t, err, sqldriver.ErrBadConn)
			assert.Empty(t, sent)
			assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
			recordEvidence(t, "P-05", map[string]any{"targetStatementRelayCount": len(sent), "attempt": env.mgr.Counters().Attempts})
		})

		t.Run("I-03 存在しない専用スキーマの測定用の構築は接続を拒む", func(t *testing.T) {
			t.Parallel()
			dbCfg, osCfg, connCfg := testConfigs(t)
			_, err := driver.NewMeasuredDB(dbCfg, osCfg, connCfg, driver.MeasurementOptions{Schema: uniqueKey(t)})
			require.ErrorIs(t, err, driver.ErrUnexpectedSearchPath)
			recordEvidence(t, "I-03", map[string]any{"connectionRejectedByAfterConnect": true})
		})
	})
}

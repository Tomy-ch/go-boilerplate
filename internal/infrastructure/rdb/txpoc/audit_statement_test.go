package txpoc_test

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	auditIntParam     = "SELECT $1::int4"
	auditNotSentProbe = "SELECT 'auditpoc-probe'"
)

func TestAuditPoCStatement(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A01 Gen の書込みと Raw の読み取りを、1 つの tx の操作として記録する", auditGormCommit)
		t.Run("A09 40001 の後の再試行を、2 回目の試行として記録する", auditRetry)
		t.Run("A12 サーバーで遅れた文を 1 件として記録する", auditSlow)
		t.Run("A13 ロック待ちの文を、待つ側と塞ぐ側の区間に分けて記録する", auditLockWait)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A02 送信の前に失敗した文を、届いたと数えない", auditNotSent)
		t.Run("A03 引数をサーバーが拒否した文を、実行の記録が無い拒否として残す", auditBindRejected)
		t.Run("A04 準備で拒否された文を、1 件の拒否として残す", auditPrepareRejected)
		t.Run("A05 一意制約の失敗を、実行の記録がある拒否として残す", auditUniqueViolation)
		t.Run("A06 業務エラーの取り消しを、SQL の失敗と分けて記録する", auditBusinessError)
	})
}

func auditGormCommit(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A01", envOptions{})
	key := uniqueKey(t)
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		db, err := gormTx(ctx)
		if err != nil {
			return err
		}
		if err := query.Use(db).Outbox.WithContext(ctx).Create(newOutboxModel(key, "http")); err != nil {
			return err
		}
		var got []string
		if err := db.WithContext(ctx).Raw("SELECT aggregate_id FROM outbox WHERE aggregate_id = ?", key).Scan(&got).Error; err != nil {
			return err
		}
		sec.SetRowsReturned(int64(len(got)))
		return nil
	})

	require.NoError(t, err)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

func auditRetry(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A09", envOptions{})
	key := uniqueKey(t)
	ctx, sec := env.section(context.Background(), t, mainSection)
	injected := 0

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if err := insertOutboxInTx(ctx, key); err != nil {
			return err
		}
		if injected == 0 {
			injected++
			return raise(ctx, txOf(t, ctx), "40001")
		}
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, int64(2), env.mgr.Counters().Attempts)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

func auditSlow(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A12", envOptions{})
	ctx, sec := env.section(context.Background(), t, mainSection)

	start := time.Now()
	err := env.mgr.Do(ctx, func(ctx context.Context) error { return execInTx(ctx, "SELECT pg_sleep(0.3)") })

	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func lockOutboxRow(ctx context.Context, key string) error {
	tx, err := ctxTx(ctx)
	if err != nil {
		return err
	}
	var got string
	return tx.QueryRowContext(ctx, "SELECT aggregate_id FROM outbox WHERE aggregate_id = $1 FOR UPDATE", key).Scan(&got)
}

func auditLockWait(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A13", envOptions{maxConns: 2})
	key := uniqueKey(t)
	env.seedOutbox(t, key)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	blockerCtx, blocker := env.section(ctx, t, "blocker")
	waiterCtx, waiter := env.section(ctx, t, "waiter")
	locked, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { closeOnce(release) })

	blockerDone, waiterDone := make(chan error, 1), make(chan error, 1)
	go func() {
		blockerDone <- env.mgr.Do(blockerCtx, func(ctx context.Context) error {
			if err := lockOutboxRow(ctx, key); err != nil {
				return err
			}
			blocker.SetRowsReturned(1)
			close(locked)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	waitClosed(t, locked, "塞ぐ側のロック")
	blockerPID := env.connectedPID(t)
	go func() {
		waiterDone <- env.mgr.Do(waiterCtx, func(ctx context.Context) error {
			if err := lockOutboxRow(ctx, key); err != nil {
				return err
			}
			waiter.SetRowsReturned(1)
			return nil
		})
	}()
	blockedByPeer := false
	require.Eventually(t, func() bool {
		waiterPID, by, waiting := env.lockPair(t)
		blockedByPeer = waiting && by == blockerPID && waiterPID != blockerPID
		return waiting
	}, 10*time.Second, 20*time.Millisecond)
	waiter.ConfirmActivity()
	close(release)

	blockerErr, waiterErr := receiveError(t, blockerDone), receiveError(t, waiterDone)
	require.NoError(t, blockerErr)
	require.NoError(t, waiterErr)
	env.shutdown(t)
	env.verify(t,
		blocker.Record(decisionOf(blockerErr), nil, nil),
		waiter.Record(decisionOf(waiterErr), nil, map[string]any{"blockedByPeer": blockedByPeer}))
}

func auditNotSent(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A02", envOptions{})
	warmCtx, _ := env.section(context.Background(), t, "warmup")
	ctx, sec := env.section(context.Background(), t, mainSection)
	var sendErr error
	var sent []txpoc.RelayEvent

	require.NoError(t, env.withPgxConn(warmCtx, func(c *pgx.Conn) error {
		if _, err := c.Exec(warmCtx, auditIntParam, int64(1)); err != nil {
			return err
		}
		before := len(env.relay.Events())
		_, sendErr = c.Exec(ctx, auditIntParam, int64(1)<<40)
		_, err := c.Exec(ctx, auditNotSentProbe)
		sent = env.relay.Events()[before:]
		return err
	}))

	require.Error(t, sendErr)
	executes, probed := 0, false
	for _, e := range sent {
		if e.Command == txpoc.CommandExecute {
			executes++
		}
		probed = probed || e.SQL == auditNotSentProbe
	}
	if executes == 0 && probed {
		sec.ProveNotSent(1)
	}
	env.shutdown(t)
	env.verify(t, sec.Record(decisionNone, nil, map[string]any{
		"safeToRetry": pgconn.SafeToRetry(sendErr), "executesOnWire": executes, "probeOnWire": probed,
	}))
}

func auditRejected(t *testing.T, caseID, sql string, arg any) {
	t.Helper()
	env := newAuditEnv(t, caseID, envOptions{})
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		_, err := txOf(t, ctx).ExecContext(ctx, sql, arg)
		return err
	})

	require.Error(t, err)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func auditBindRejected(t *testing.T) {
	t.Parallel()
	auditRejected(t, "A03", auditIntParam, "not-a-number")
}

func auditPrepareRejected(t *testing.T) {
	t.Parallel()
	auditRejected(t, "A04", "SELEC $1::int4", 1)
}

func auditUniqueViolation(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A05", envOptions{})
	key := uniqueKey(t)
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if err := insertIdempotencyKey(ctx, txOf(t, ctx), key); err != nil {
			return err
		}
		return insertIdempotencyKey(ctx, txOf(t, ctx), key)
	})

	require.ErrorIs(t, err, apperror.ErrConflict)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), map[string]int{"idempotencyKeys": env.idempotencyRows(t, key)}, nil))
}

func auditBusinessError(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A06", envOptions{})
	key := uniqueKey(t)
	errBusiness := xerrors.New("business")
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if err := insertOutboxInTx(ctx, key); err != nil {
			return err
		}
		return errBusiness
	})

	require.ErrorIs(t, err, errBusiness)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

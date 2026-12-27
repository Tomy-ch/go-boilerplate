package txpoc_test

import (
	"context"
	"regexp"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const auditPatientTimeout = 15 * time.Second

var waitingAcquire = regexp.MustCompile(`(?m)^\S+ "pool\.acquire" [^\n]* unfinished$`)

func TestAuditPoCOutcome(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A07a 届く前に切断された COMMIT を、送ったか不明として残す", auditCommitDropped)
		t.Run("A07b COMMIT に返った 40001 を、文の失敗と確定の不明に分けて残す", auditCommitRejected)
		t.Run("A07c COMMIT に返った取り消しの札を、tx の取り消しとして残す", auditCommitRolledBack)
		t.Run("A08a 応答が遅れた COMMIT を、行が見えていても不明として残す", auditCommitResponseLate)
		t.Run("A08b 応答を失った ROLLBACK を、取り消しの確認が無いまま残す", auditRollbackResponseLost)
		t.Run("A10 実行中に取り消した文を不明とし、続く ROLLBACK を未送信とする", auditCanceledWhileRunning)
		t.Run("A11a 始める前に取り消した要求には、呼び出しが無い", auditCanceledBeforeDo)
		t.Run("A11b 接続を待つ間に取り消した要求には、呼び出しが無い", auditCanceledWhileWaiting)
		t.Run("A11c tx を開いた後に取り消した要求には、業務の文が無い", auditCanceledBeforeSQL)
		t.Run("N11 COMMIT の前に切られた接続の FATAL を、文の結果にも届いた証拠にも入れない", auditConnectionKilled)
	})
}

func auditCommitDropped(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A07a", envOptions{})
	key := uniqueKey(t)
	d := newDirective()
	d.Action = actionDrop
	env.relay.Expect(commandCommit, d)
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error { return insertOutboxInTx(ctx, key) })

	require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

func auditCommitRejected(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A07b", envOptions{})
	env.installDeferredFailure(t, "40001")
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error { return execInTx(ctx, "INSERT INTO commit_probe VALUES (1)") })

	require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
	assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
	var kept int
	require.NoError(t, env.admin.QueryRow(context.Background(), "SELECT count(*) FROM "+env.table("commit_probe")).Scan(&kept))
	assert.Zero(t, kept)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func auditCommitRolledBack(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A07c", envOptions{})
	key := uniqueKey(t)
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if err := insertOutboxInTx(ctx, key); err != nil {
			return err
		}
		_ = raise(ctx, txOf(t, ctx), "23505")
		return nil
	})

	require.Error(t, err)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

func auditCommitResponseLate(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A08a", envOptions{})
	key := uniqueKey(t)
	d := newDirective()
	env.relay.Expect(commandCommit, d)
	t.Cleanup(func() { closeOnce(d.Release) })
	ctx, sec := env.section(context.Background(), t, mainSection)

	done := make(chan error, 1)
	go func() {
		done <- env.mgr.Do(ctx, func(ctx context.Context) error { return insertOutboxInTx(ctx, key) })
	}()
	waitClosed(t, d.Reached, "COMMIT")
	visibleWhileHeld := assert.Eventually(t, func() bool { return env.outboxRows(t, key) == 1 }, 5*time.Second, 20*time.Millisecond)
	err := receiveError(t, done)

	require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
	close(d.Release)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), map[string]any{"visibleWhileHeld": visibleWhileHeld}))
}

func auditRollbackResponseLost(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A08b", envOptions{})
	key := uniqueKey(t)
	d := newDirective()
	env.relay.Expect(commandRollback, d)
	t.Cleanup(func() { closeOnce(d.Release) })
	errBusiness := xerrors.New("business")
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if err := insertOutboxInTx(ctx, key); err != nil {
			return err
		}
		return errBusiness
	})

	require.ErrorIs(t, err, errBusiness)
	waitClosed(t, d.Held, "ROLLBACK の応答")
	close(d.Release)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

func auditCanceledWhileRunning(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A10", envOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, sec := env.section(ctx, t, mainSection)

	done := make(chan error, 1)
	go func() {
		done <- env.mgr.Do(ctx, func(ctx context.Context) error { return execInTx(ctx, "SELECT pg_sleep(30)") })
	}()
	require.Eventually(t, func() bool {
		_, sleeping := env.sleepingBackend(t)
		return sleeping
	}, 10*time.Second, 20*time.Millisecond)
	sec.ConfirmActivity()
	cancel()
	err := receiveError(t, done)

	require.ErrorIs(t, err, apperror.ErrCanceled)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func auditCanceledBeforeDo(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A11a", envOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ctx, sec := env.section(ctx, t, mainSection)

	err := env.mgr.Do(ctx, func(context.Context) error { return nil })

	require.ErrorIs(t, err, apperror.ErrCanceled)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func auditCanceledWhileWaiting(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A11b", envOptions{})
	held, err := env.sqlDB.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, sec := env.section(ctx, t, mainSection)

	done := make(chan error, 1)
	go func() { done <- env.mgr.Do(ctx, func(context.Context) error { return nil }) }()
	require.Eventually(t, func() bool { return waitingAcquire.MatchString(env.spans.Render()) }, 5*time.Second, 5*time.Millisecond)
	assert.Never(t, func() bool { return len(done) > 0 }, 100*time.Millisecond, 10*time.Millisecond)
	cancel()
	err = receiveError(t, done)

	require.ErrorIs(t, err, apperror.ErrCanceled)
	assert.Equal(t, int64(1), env.measured.Stats().CanceledAcquireCount())
	require.NoError(t, held.Close())
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func auditCanceledBeforeSQL(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A11c", envOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, sec := env.section(ctx, t, mainSection)

	err := env.mgr.Do(ctx, func(context.Context) error {
		cancel()
		return nil
	})

	require.ErrorIs(t, err, apperror.ErrCanceled)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), nil, nil))
}

func auditConnectionKilled(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "N11", envOptions{commitTimeout: auditPatientTimeout})
	key := uniqueKey(t)
	d := newDirective()
	d.Action = txpoc.ActionHoldRequest
	env.relay.Expect(commandCommit, d)
	t.Cleanup(func() { closeOnce(d.Release) })
	ctx, sec := env.section(context.Background(), t, mainSection)

	done := make(chan error, 1)
	go func() {
		done <- env.mgr.Do(ctx, func(ctx context.Context) error { return insertOutboxInTx(ctx, key) })
	}()
	waitClosed(t, d.Reached, "COMMIT")
	var terminated bool
	require.NoError(t, env.admin.QueryRow(context.Background(),
		"SELECT pg_terminate_backend($1)", env.connectedPID(t)).Scan(&terminated))
	require.True(t, terminated)
	err := receiveError(t, done)

	require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
	close(d.Release)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), nil))
}

package txpoc_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (e *pocEnv) installDeferredFailure(t *testing.T, sqlstate string) {
	t.Helper()
	ctx := context.Background()
	stmts := []string{
		"CREATE FUNCTION " + e.table("txpoc_deferred_fail") + "() RETURNS trigger LANGUAGE plpgsql AS " +
			"$$ BEGIN RAISE EXCEPTION 'txpoc deferred' USING ERRCODE = '" + sqlstate + "'; END $$",
		"CREATE TABLE " + e.table("commit_probe") + " (id int)",
		"CREATE CONSTRAINT TRIGGER txpoc_deferred_fail AFTER INSERT ON " + e.table("commit_probe") +
			" DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION " + e.table("txpoc_deferred_fail") + "()",
	}
	for _, s := range stmts {
		_, err := admin(t).Exec(ctx, s)
		require.NoError(t, err)
	}
}

func TestTxPoCRetry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("R-01 fn の中の 40001 は tx 全体を再試行し、1 回目の書込みは残らない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			var attempt atomic.Int32

			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				n := attempt.Add(1)
				tx := txOf(t, ctx)
				if err := insertIdempotencyKey(ctx, tx, key); err != nil {
					return err
				}
				if err := insertOutbox(ctx, tx, key); err != nil {
					return err
				}
				if n == 1 {
					return raise(ctx, tx, "40001")
				}
				return nil
			})

			require.NoError(t, err)
			c := env.relay.Counts()
			assert.Equal(t, int32(2), attempt.Load())
			assert.Equal(t, int64(2), env.mgr.Counters().Attempts)
			assert.Equal(t, 2, c.Begin)
			assert.Equal(t, 1, c.Commit)
			assert.Equal(t, 1, c.Rollback)
			assert.Equal(t, 1, env.idempotencyRows(t, key))
			assert.Equal(t, 1, env.outboxRows(t, key))
			recordEvidence(t, "R-01", map[string]any{"counts": c, "attempt": attempt.Load()})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("R-03 毎回 40001 なら上限で止め、既存の分類で返す", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{maxAttempts: 3})

			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return raise(ctx, txOf(t, ctx), "40001")
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Equal(t, int64(3), env.mgr.Counters().Attempts)
			assert.Equal(t, 0, env.relay.Counts().Commit)
			recordEvidence(t, "R-03", map[string]any{"attempt": env.mgr.Counters().Attempts, "counts": env.relay.Counts()})
		})

		t.Run("R-04 backoff の待機中にキャンセルされたら次の試行をしない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{maxAttempts: 5})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				err := raise(ctx, txOf(t, ctx), "40001")
				cancel()
				return err
			})

			require.Error(t, err)
			assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
			recordEvidence(t, "R-04", map[string]any{"attempt": env.mgr.Counters().Attempts})
		})

		for _, tc := range []struct {
			id, code string
			want     error
		}{
			{"R-05a", "55P03", apperror.ErrUnavailable},
			{"R-05b", "57014", apperror.ErrUnavailable},
			{"R-05c", "23505", apperror.ErrConflict},
		} {
			t.Run(tc.id+" fn の中の "+tc.code+" は再試行しない", func(t *testing.T) {
				t.Parallel()
				env := newPocEnv(t, envOptions{})

				err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
					return raise(ctx, txOf(t, ctx), tc.code)
				})

				require.ErrorIs(t, err, tc.want)
				assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
				recordEvidence(t, tc.id, map[string]any{"attempt": env.mgr.Counters().Attempts})
			})
		}

		t.Run("R-06 COMMIT が返した 40001 は不明として再試行しない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			env.installDeferredFailure(t, "40001")

			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				_, err := txOf(t, ctx).ExecContext(ctx, "INSERT INTO commit_probe VALUES (1)")
				return err
			})

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.NotErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
			assert.Equal(t, 1, env.relay.Counts().Commit)
			recordEvidence(t, "R-06", map[string]any{"attempt": env.mgr.Counters().Attempts, "resultClass": "outcomeUnknown"})
		})

		t.Run("R-07 失敗した文を握りつぶした tx の COMMIT は rollback の確定として返る", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)

			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				tx := txOf(t, ctx)
				if err := insertOutbox(ctx, tx, key); err != nil {
					return err
				}
				_ = raise(ctx, tx, "23505")
				return nil
			})

			require.Error(t, err)
			assert.NotErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
			assert.Equal(t, 0, env.outboxRows(t, key))
			recordEvidence(t, "R-07", map[string]any{"resultClass": "rollbackConfirmed"})
		})
	})
}

func TestTxPoCCancel(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("C-3a1 COMMIT の応答待ちの間の要求のキャンセルは COMMIT を止めない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			d := newDirective()
			env.relay.Expect(commandCommit, d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			done := make(chan error, 1)
			go func() {
				done <- env.mgr.Do(ctx, func(ctx context.Context) error {
					return insertOutbox(ctx, txOf(t, ctx), key)
				})
			}()
			waitClosed(t, d.Reached, "COMMIT")
			cancel()
			close(d.Release)

			require.NoError(t, <-done)
			assert.Equal(t, 1, env.outboxRows(t, key))
			recordEvidence(t, "C-3a1", map[string]any{"resultClass": "success"})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("C-0a BEGIN の応答待ちでキャンセルされたら業務の文へ進まずすぐ返る", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			d := newDirective()
			env.relay.Expect(commandBegin, d)
			t.Cleanup(func() { closeOnce(d.Release) })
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
			start := time.Now()
			cancel()
			err := <-done
			elapsed := time.Since(start)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Less(t, elapsed, returnTolerance)
			assert.Equal(t, int32(0), reached.Load())
			recordEvidence(t, "C-0a", map[string]any{"durationsMs": elapsed.Milliseconds(), "reached": reached.Load()})
		})

		t.Run("C-2 fn の後にキャンセルされていたら COMMIT を送らず rollback する", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				if err := insertOutbox(ctx, txOf(t, ctx), key); err != nil {
					return err
				}
				cancel()
				return nil
			})

			require.ErrorIs(t, err, apperror.ErrCanceled)
			c := env.relay.Counts()
			assert.Equal(t, 0, c.Commit)
			assert.Equal(t, 1, c.Rollback)
			assert.Equal(t, 0, env.outboxRows(t, key))
			recordEvidence(t, "C-2", map[string]any{"counts": c})
		})

		t.Run("C-3a2 COMMIT の応答が commit の期限を過ぎたら不明を返し、行は確定している", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			d := newDirective()
			env.relay.Expect(commandCommit, d)
			t.Cleanup(func() { closeOnce(d.Release) })

			start := time.Now()
			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return insertOutbox(ctx, txOf(t, ctx), key)
			})
			elapsed := time.Since(start)

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Less(t, elapsed, testCommitTimeout+returnTolerance)
			assert.Eventually(t, func() bool { return env.outboxRows(t, key) == 1 }, 5*time.Second, 50*time.Millisecond)
			recordEvidence(t, "C-3a2", map[string]any{"durationsMs": elapsed.Milliseconds(), "resultClass": "outcomeUnknown"})
		})

		t.Run("C-3b COMMIT を転送せずに切断されたら不明を返し、行は確定していない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			d := newDirective()
			d.Action = actionDrop
			env.relay.Expect(commandCommit, d)

			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return insertOutbox(ctx, txOf(t, ctx), key)
			})

			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
			assert.Eventually(t, func() bool { return env.outboxRows(t, key) == 0 }, 5*time.Second, 50*time.Millisecond)
			recordEvidence(t, "C-3b", map[string]any{"resultClass": "outcomeUnknown"})
		})

		t.Run("C-4a ROLLBACK の応答待ちは後始末の期限で打ち切って返る", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			d := newDirective()
			env.relay.Expect(commandRollback, d)
			t.Cleanup(func() { closeOnce(d.Release) })
			errBusiness := xerrors.New("business")

			start := time.Now()
			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return errBusiness
			})
			elapsed := time.Since(start)

			require.ErrorIs(t, err, errBusiness)
			assert.Equal(t, 1, env.relay.Counts().Rollback)
			assert.GreaterOrEqual(t, elapsed, testCleanupTimeout)
			assert.Less(t, elapsed, testCleanupTimeout+returnTolerance)
			recordEvidence(t, "C-4a", map[string]any{"durationsMs": elapsed.Milliseconds()})
		})
	})
}

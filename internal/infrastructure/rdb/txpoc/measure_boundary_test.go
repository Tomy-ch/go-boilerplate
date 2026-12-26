package txpoc_test

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTxPoCBoundary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("B-01 Do の中の単発の書込みは Manager の tx 1 本で確定する", measureBoundaryB01)
		t.Run("B-02 idempotency_keys と outbox は同じ tx で 1 行ずつ確定する", measureBoundaryB02)
		t.Run("B-03 入れ子の Do は外側の tx をそのまま使う", measureBoundaryB03)
		t.Run("B-09 並行する 2 要求の tx は混ざらない", measureBoundaryB09)
		t.Run("B-12 SET LOCAL は次の Do に持ち越されない", measureBoundaryB12)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("B-05 fn が書込みの後にエラーを返すと rollback し行は残らない", measureBoundaryB05)
		t.Run("B-06 fn の panic は rollback してから伝わる", measureBoundaryB06)
		t.Run("B-08 終了した tx の gorm.DB・DAO・sql.Tx を使うと ErrTxDone で文は送られない", measureBoundaryB08)
		t.Run("B-11 LOCAL なしの SET は同じ接続の次の Do に持ち越される", measureBoundaryB11)
	})
}

func measureBoundaryB01(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)
	before := env.relay.Counts()
	var reached atomic.Int32

	err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
		reached.Add(1)
		return insertOutbox(ctx, txOf(t, ctx), key)
	})

	require.NoError(t, err)
	after := env.relay.Counts()
	assert.Equal(t, int32(1), reached.Load())
	assert.Equal(t, 1, after.Begin-before.Begin)
	assert.Equal(t, 1, after.Commit-before.Commit)
	assert.Equal(t, 0, after.Rollback-before.Rollback)
	assert.Equal(t, 0, after.Savepoint-before.Savepoint)
	assert.Equal(t, int64(1), env.mgr.Counters().ConnCalls)
	assert.Equal(t, 1, env.outboxRows(t, key))
	assert.Equal(t, int32(0), env.acquiredConns())
	recordEvidence(t, "B-01", map[string]any{
		"reached": reached.Load(), "counts": after, "attempt": env.mgr.Counters().Attempts,
	})
}

func measureBoundaryB02(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)

	err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
		tx := txOf(t, ctx)
		if err := insertIdempotencyKey(ctx, tx, key); err != nil {
			return err
		}
		return insertOutbox(ctx, tx, key)
	})

	require.NoError(t, err)
	c := env.relay.Counts()
	assert.Equal(t, 1, c.Begin)
	assert.Equal(t, 1, c.Commit)
	assert.Equal(t, 1, env.idempotencyRows(t, key))
	assert.Equal(t, 1, env.outboxRows(t, key))
	recordEvidence(t, "B-02", map[string]any{"counts": c})
}

func measureBoundaryB03(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	var outer, inner *sql.Tx

	err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
		outer = txOf(t, ctx)
		return env.mgr.Do(ctx, func(ctx context.Context) error {
			inner = txOf(t, ctx)
			return nil
		})
	})

	require.NoError(t, err)
	assert.Same(t, outer, inner)
	c := env.relay.Counts()
	assert.Equal(t, 1, c.Begin)
	assert.Equal(t, 1, c.Commit)
	recordEvidence(t, "B-03", map[string]any{"counts": c, "innerSameTx": outer == inner})
}

func measureBoundaryB09(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	var wg sync.WaitGroup
	type seen struct{ pid1, pid2, x1, x2 string }
	results := make([]seen, 2)

	for i := range results {
		wg.Go(func() {
			assert.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
				tx, err := ctxTx(ctx)
				if err != nil {
					return err
				}
				r := &results[i]
				if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()::text, pg_current_xact_id()::text").
					Scan(&r.pid1, &r.x1); err != nil {
					return err
				}
				return tx.QueryRowContext(ctx, "SELECT pg_backend_pid()::text, pg_current_xact_id()::text").Scan(&r.pid2, &r.x2)
			}))
		})
	}
	wg.Wait()

	for _, r := range results {
		assert.Equal(t, r.pid1, r.pid2)
		assert.Equal(t, r.x1, r.x2)
	}
	assert.NotEqual(t, results[0].x1, results[1].x1)
	recordEvidence(t, "B-09", map[string]any{"txMixCount": 0})
}

func measureBoundaryB12(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{maxConns: 1})
	var first, second string

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		tx := txOf(t, ctx)
		if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '1234ms'"); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT pg_backend_pid()::text").Scan(&first)
	}))
	var setting string
	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		tx := txOf(t, ctx)
		if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()::text").Scan(&second); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SHOW lock_timeout").Scan(&setting)
	}))

	require.Equal(t, first, second)
	assert.NotEqual(t, "1234ms", setting)
	recordEvidence(t, "B-12", map[string]any{"carriedOver": setting == "1234ms"})
}

func measureBoundaryB05(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)
	errBusiness := xerrors.New("business")

	err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
		if err := insertOutbox(ctx, txOf(t, ctx), key); err != nil {
			return err
		}
		return errBusiness
	})

	require.ErrorIs(t, err, errBusiness)
	c := env.relay.Counts()
	assert.Equal(t, 1, c.Begin)
	assert.Equal(t, 0, c.Commit)
	assert.Equal(t, 1, c.Rollback)
	assert.Equal(t, 0, env.outboxRows(t, key))
	assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
	recordEvidence(t, "B-05", map[string]any{"counts": c})
}

func measureBoundaryB06(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)

	assert.PanicsWithValue(t, "boom", func() {
		_ = env.mgr.Do(context.Background(), func(ctx context.Context) error {
			if err := insertOutbox(ctx, txOf(t, ctx), key); err != nil {
				return err
			}
			panic("boom")
		})
	})

	c := env.relay.Counts()
	assert.Equal(t, 0, c.Commit)
	assert.Equal(t, 1, c.Rollback)
	assert.Equal(t, 0, env.outboxRows(t, key))
	assert.Equal(t, int32(0), env.acquiredConns())
	recordEvidence(t, "B-06", map[string]any{"counts": c})
}

func measureBoundaryB08(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	var leaked *sql.Tx
	var leakedDB *gorm.DB

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		leaked = txOf(t, ctx)
		var err error
		leakedDB, err = gormTx(ctx)
		return err
	}))
	before := env.relay.Counts()

	_, err := leaked.ExecContext(context.Background(), "SELECT 1")

	require.ErrorIs(t, err, sql.ErrTxDone)
	require.ErrorIs(t, leakedDB.Exec("SELECT 1").Error, sql.ErrTxDone)
	require.ErrorIs(t, query.Use(leakedDB).Outbox.WithContext(context.Background()).Create(newOutboxModel(uniqueKey(t), "http")), sql.ErrTxDone)
	after := env.relay.Counts()
	assert.Equal(t, before, after)
	recordEvidence(t, "B-08", map[string]any{"statementsAfterEnd": after.Execute + after.Other - before.Execute - before.Other})
}

func measureBoundaryB11(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{maxConns: 1})
	var setting string

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		_, err := txOf(t, ctx).ExecContext(ctx, "SET lock_timeout = '4321ms'")
		return err
	}))
	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		return txOf(t, ctx).QueryRowContext(ctx, "SHOW lock_timeout").Scan(&setting)
	}))

	assert.Equal(t, "4321ms", setting)
	recordEvidence(t, "B-11", map[string]any{"carriedOver": setting == "4321ms"})
}

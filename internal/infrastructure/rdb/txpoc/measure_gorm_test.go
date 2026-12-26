package txpoc_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const pingSQL = "-- ping"

var errNoGorm = xerrors.New("no gorm in context")

type txIdentity struct {
	Pid  int32
	Xact string
}

func gormTx(ctx context.Context) (*gorm.DB, error) {
	db, ok := txpoc.GormFromContext(ctx)
	if !ok {
		return nil, errNoGorm
	}
	return db, nil
}

func newOutboxModel(aggregateID, channel string) *model.Outbox {
	return &model.Outbox{
		AggregateType: "txpoc", AggregateID: aggregateID, EventType: "txpoc.v1", Payload: "{}", DeliveryChannel: channel,
	}
}

func readIdentities(ctx context.Context, key string) (gen, raw, own txIdentity, err error) {
	db, err := gormTx(ctx)
	if err != nil {
		return gen, raw, own, err
	}
	o := query.Use(db).Outbox
	if err = o.WithContext(ctx).Create(newOutboxModel(key, "http")); err != nil {
		return gen, raw, own, err
	}
	err = o.WithContext(ctx).
		Select(field.NewUnsafeFieldRaw("pg_backend_pid() AS pid"), field.NewUnsafeFieldRaw("pg_current_xact_id()::text AS xact")).
		Where(o.AggregateID.Eq(key)).
		Scan(&gen)
	if err != nil {
		return gen, raw, own, err
	}
	if err = db.Raw("SELECT pg_backend_pid() AS pid, pg_current_xact_id()::text AS xact").Scan(&raw).Error; err != nil {
		return gen, raw, own, err
	}
	tx, err := ctxTx(ctx)
	if err != nil {
		return gen, raw, own, err
	}
	err = tx.QueryRowContext(ctx, "SELECT pg_backend_pid(), pg_current_xact_id()::text").Scan(&own.Pid, &own.Xact)
	return gen, raw, own, err
}

func whereConditions(db *gorm.DB) int {
	where, ok := db.Statement.Clauses["WHERE"].Expression.(clause.Where)
	if !ok {
		return 0
	}
	return len(where.Exprs)
}

func (e *pocEnv) backends(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", e.schema).Scan(&n))
	return n
}

func TestTxPoCGorm(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("B-04 Gen と Raw は Manager の tx を使い、並行する要求の tx と混ざらない", measureGormB04)
		t.Run("B-10 tx ごとの gorm.Open は物理接続も文も増やさない", measureGormB10)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("B-07 Do の外の 2 文は文ごとに確定し、2 文目が失敗しても 1 文目は残る", measureGormB07)
		t.Run("B-13 負例 連鎖した gorm.DB を試行のあいだで使い回すと条件が溜まる", measureGormB13)
		t.Run("N-01 負例 SkipDefaultTransaction が false なら共有の sql.DB で GORM が tx を開く", measureGormN01)
		t.Run("N-02 負例 SkipDefaultTransaction が false なら別の sql.Conn で GORM が tx を開く", measureGormN02)
		t.Run("N-03 負例 DisableNestedTransaction が false なら入れ子の Transaction が savepoint を作る", measureGormN03)
	})
}

func measureGormB04(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keys := []string{uniqueKey(t), uniqueKey(t)}
	ready := []chan struct{}{make(chan struct{}), make(chan struct{})}
	own := make([]txIdentity, len(keys))
	done := make(chan error, len(keys))

	for i := range keys {
		go func() {
			done <- env.mgr.Do(ctx, func(ctx context.Context) error {
				closeOnce(ready[i])
				select {
				case <-ready[1-i]:
				case <-ctx.Done():
					return ctx.Err()
				}
				gen, raw, tx, err := readIdentities(ctx, keys[i])
				if err != nil {
					return err
				}
				assert.Equal(t, tx, gen)
				assert.Equal(t, tx, raw)
				own[i] = tx
				return nil
			})
		}()
	}
	for range keys {
		require.NoError(t, <-done)
	}

	c := env.relay.Counts()
	assert.NotEmpty(t, own[0].Xact)
	assert.NotEqual(t, own[0], own[1])
	assert.Equal(t, 2, c.Begin)
	assert.Equal(t, 2, c.Commit)
	assert.Equal(t, 0, c.Savepoint)
	assert.Equal(t, 1, env.outboxRows(t, keys[0]))
	assert.Equal(t, 1, env.outboxRows(t, keys[1]))
	if t.Failed() {
		return
	}
	recordEvidence(t, "B-04", map[string]any{"pidEqual": true, "xactIdEqual": true, "txMixCount": 0, "counts": c})
}

func measureGormB10(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	var before, after []txpoc.RelayEvent
	var backendsBefore, backendsAfter int
	var pid, openedPid int32

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		if err := backendPID(ctx, &pid); err != nil {
			return err
		}
		backendsBefore = env.backends(t)
		before = env.relay.Events()
		db, err := txpoc.OpenGorm(txOf(t, ctx), txpoc.GormConfig())
		after = env.relay.Events()
		backendsAfter = env.backends(t)
		if err != nil {
			return err
		}
		return db.WithContext(ctx).Raw("SELECT pg_backend_pid()").Scan(&openedPid).Error
	}))

	pings := 0
	for _, e := range after[len(before):] {
		if e.SQL == pingSQL {
			pings++
		}
	}
	assert.Equal(t, 1, backendsBefore)
	assert.Equal(t, backendsBefore, backendsAfter)
	assert.Equal(t, pid, openedPid)
	recordEvidence(t, "B-10", map[string]any{
		"newPhysicalConnections": backendsAfter - backendsBefore,
		"initStatements":         len(after) - len(before),
		"pingStatements":         pings,
	})
}

func measureGormB07(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	ctx := context.Background()
	first, second := uniqueKey(t), uniqueKey(t)
	db, err := txpoc.OpenGorm(env.sqlDB, txpoc.GormConfig())
	require.NoError(t, err)
	o := query.Use(db).Outbox

	require.NoError(t, o.WithContext(ctx).Create(newOutboxModel(first, "http")))
	err = o.WithContext(ctx).Create(newOutboxModel(second, "invalid"))

	require.ErrorContains(t, err, "23514")
	c := env.relay.Counts()
	assert.Equal(t, 0, c.Begin)
	assert.Equal(t, 0, c.Savepoint)
	assert.Equal(t, int64(0), env.mgr.Counters().Attempts)
	assert.Equal(t, 1, env.outboxRows(t, first))
	assert.Equal(t, 0, env.outboxRows(t, second))
	recordEvidence(t, "B-07", map[string]any{
		"outsideManagerBegin": c.Begin, "savepoint": c.Savepoint, "firstRowVisibleAfter": env.outboxRows(t, first) == 1,
	})
}

func measureGormB13(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)
	var chain *gorm.DB
	var reused, fresh []int
	var reusedErr error

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		db, err := gormTx(ctx)
		if err != nil {
			return err
		}
		if chain == nil {
			chain = db.Table("outbox")
		}
		chain = chain.Where("aggregate_id = ?", key)
		reused = append(reused, whereConditions(chain))

		perTx := db.Table("outbox").Where("aggregate_id = ?", key)
		fresh = append(fresh, whereConditions(perTx))
		var n int64
		if err := perTx.Count(&n).Error; err != nil {
			return err
		}
		if len(fresh) == 1 {
			return raise(ctx, txOf(t, ctx), "40001")
		}
		reusedErr = chain.Count(&n).Error
		return nil
	}))

	assert.Equal(t, []int{1, 2}, reused)
	assert.Equal(t, []int{1, 1}, fresh)
	require.ErrorIs(t, reusedErr, sql.ErrTxDone)
	recordEvidence(t, "B-13", map[string]any{
		"reusedChainAccumulates": reused[1] > reused[0], "freshPerTxAccumulates": fresh[1] > fresh[0],
	})
}

func measureGormN01(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})

	c := createWithDefaultTransaction(t, env, env.sqlDB)

	recordEvidence(t, "N-01", map[string]any{"outsideManagerBegin": c.Begin, "savepoint": c.Savepoint})
}

func measureGormN02(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	conn, err := env.sqlDB.Conn(context.Background())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	c := createWithDefaultTransaction(t, env, conn)

	recordEvidence(t, "N-02", map[string]any{"outsideManagerBegin": c.Begin, "savepoint": c.Savepoint})
}

func createWithDefaultTransaction(t *testing.T, env *pocEnv, pool gorm.ConnPool) txpoc.RelayCounts {
	t.Helper()
	key := uniqueKey(t)
	cfg := txpoc.GormConfig()
	cfg.SkipDefaultTransaction = false
	db, err := txpoc.OpenGorm(pool, cfg)
	require.NoError(t, err)

	require.NoError(t, query.Use(db).Outbox.WithContext(context.Background()).Create(newOutboxModel(key, "http")))

	c := env.relay.Counts()
	assert.GreaterOrEqual(t, c.Begin, 1)
	assert.Equal(t, 0, c.Savepoint)
	assert.Equal(t, int64(0), env.mgr.Counters().Attempts)
	assert.Equal(t, 1, env.outboxRows(t, key))
	return c
}

func measureGormN03(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		cfg := txpoc.GormConfig()
		cfg.DisableNestedTransaction = false
		db, err := txpoc.OpenGorm(txOf(t, ctx), cfg)
		if err != nil {
			return err
		}
		return db.WithContext(ctx).Transaction(func(nested *gorm.DB) error {
			return query.Use(nested).Outbox.WithContext(ctx).Create(newOutboxModel(key, "http"))
		})
	}))

	c := env.relay.Counts()
	assert.GreaterOrEqual(t, c.Savepoint, 1)
	assert.Equal(t, 1, c.Begin)
	assert.Equal(t, 1, env.outboxRows(t, key))
	recordEvidence(t, "N-03", map[string]any{"savepoint": c.Savepoint, "outsideManagerBegin": c.Begin - 1})
}

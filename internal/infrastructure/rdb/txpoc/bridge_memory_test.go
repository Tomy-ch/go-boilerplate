package txpoc_test

import (
	"context"
	"runtime"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	bridgeMemoryRows = 10_000
	bridgeMemorySQL  = "SELECT gen_random_uuid(), i FROM generate_series(1::bigint, 10000) AS i"
)

type bridgeMemoryRow struct {
	ID    uuid.UUID
	Count int64
}

func readBridgeMemoryRows(ctx context.Context, t *testing.T, q driver.DBTX) uint64 {
	t.Helper()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, err := q.Query(ctx, bridgeMemorySQL)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[bridgeMemoryRow])
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	require.Len(t, got, bridgeMemoryRows)
	return after.TotalAlloc - before.TotalAlloc
}

//nolint:paralleltest // 割り当ての計数はプロセス全体のものなので、並列にすると他のテストの分が混ざる
func TestTxPoCBridgeMemory(t *testing.T) {
	dbCfg, osCfg, connCfg := testConfigs(t)
	db, err := driver.NewDB(dbCfg, osCfg, connCfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx := context.Background()

	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	readBridgeMemoryRows(ctx, t, tx)
	direct := readBridgeMemoryRows(ctx, t, tx)
	require.NoError(t, tx.Rollback(ctx))

	var bridged uint64
	m := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
	require.NoError(t, m.Do(ctx, func(ctx context.Context) error {
		q := driver.New(ctx, db)
		assert.IsType(t, (*driver.Bridge)(nil), q)
		readBridgeMemoryRows(ctx, t, q)
		bridged = readBridgeMemoryRows(ctx, t, q)
		return nil
	}))

	recordEvidence(t, "BR-01", map[string]any{
		"rows": bridgeMemoryRows, "directAllocBytes": direct, "bridgeAllocBytes": bridged,
	})
}

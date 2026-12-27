package txpoc_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/audit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	concurrentRequests = 8
	retriedRequests    = 2
)

type auditRequest struct {
	key     string
	section *audit.Section
	done    chan error
}

func TestAuditPoCRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("A17 同時の要求 8 本の操作を、混ぜずに要求ごとに記録する", auditConcurrentRequests)
		t.Run("A18 影響行数・返った行数・業務の件数を別々に記録する", auditCounts)
		t.Run("A21 文ごとに渡した名前がメトリクスに載り、tx の制御は unknown になる", auditQueryNames)
	})
}

func (e *auditEnv) openTransactions(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_stat_activity WHERE application_name = $1 AND state = 'idle in transaction'", e.schema).Scan(&n))
	return n
}

func auditConcurrentRequests(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A17", envOptions{maxConns: concurrentRequests})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	release := make(chan struct{})
	requests := make([]auditRequest, concurrentRequests)

	for i := range requests {
		requestCtx, sec := env.section(ctx, t, "r"+strconv.Itoa(i+1))
		requests[i] = auditRequest{key: uniqueKey(t), section: sec, done: make(chan error, 1)}
		attempt := 0
		go func() {
			requests[i].done <- env.mgr.Do(requestCtx, func(ctx context.Context) error {
				attempt++
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				if err := insertOutboxInTx(ctx, requests[i].key); err != nil {
					return err
				}
				if i < retriedRequests && attempt == 1 {
					return execInTx(ctx, "DO $$ BEGIN RAISE EXCEPTION 'txpoc injected' USING ERRCODE = '40001'; END $$")
				}
				return nil
			})
		}()
	}
	open := 0
	assert.Eventually(t, func() bool {
		open = env.openTransactions(t)
		return open == concurrentRequests
	}, 20*time.Second, 20*time.Millisecond)
	close(release)

	decisions := make([]string, 0, concurrentRequests)
	for _, r := range requests {
		decisions = append(decisions, decisionOf(receiveError(t, r.done)))
	}
	env.shutdown(t)
	_, summary := env.section(context.Background(), t, "summary")
	records := make([]audit.Record, 0, concurrentRequests+1)
	records = append(records, summary.Record(decisionNone, nil, map[string]any{
		"openTogether": open, "prepareOncePerConnection": env.collector.Health().PrepareMismatch == 0,
	}))
	for i, r := range requests {
		records = append(records, r.section.Record(decisions[i], env.outbox(t, r.key), nil))
	}
	env.verify(t, records...)
}

func readTwo(ctx context.Context, key string) (int64, error) {
	tx, err := ctxTx(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT aggregate_id FROM outbox WHERE aggregate_id = $1 LIMIT 2", key)
	if err != nil {
		return 0, err
	}
	n := int64(0)
	for rows.Next() {
		n++
	}
	return n, xerrors.Join(rows.Err(), rows.Close())
}

func auditCounts(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A18", envOptions{})
	key := uniqueKey(t)
	for range 3 {
		env.seedOutbox(t, key)
	}
	ctx, sec := env.section(context.Background(), t, mainSection)

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		if _, err := txOf(t, ctx).ExecContext(ctx, "UPDATE outbox SET attempts = attempts + 1 WHERE aggregate_id = $1", key); err != nil {
			return err
		}
		n, err := readTwo(ctx, key)
		if err != nil {
			return err
		}
		sec.SetRowsReturned(n)
		if err := insertIdempotencyKey(ctx, txOf(t, ctx), key); err != nil {
			return err
		}
		sec.SetBusinessCount(1)
		return nil
	})

	require.NoError(t, err)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), map[string]int{
		"outbox": env.outboxRows(t, key), "idempotencyKeys": env.idempotencyRows(t, key),
	}, nil))
}

func auditQueryNames(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "A21", envOptions{})
	key := uniqueKey(t)
	ctx, sec := env.section(context.Background(), t, mainSection)
	before := len(env.names.snapshot())

	err := env.mgr.Do(ctx, func(ctx context.Context) error {
		db, err := gormTx(ctx)
		if err != nil {
			return err
		}
		named := driver.WithQueryName(ctx, "auditpoc.outbox.create")
		if err := query.Use(db).Outbox.WithContext(named).Create(newOutboxModel(key, "http")); err != nil {
			return err
		}
		var got []string
		if err := db.WithContext(driver.WithQueryName(ctx, "auditpoc.outbox.read")).
			Raw("SELECT aggregate_id FROM outbox WHERE aggregate_id = ?", key).Scan(&got).Error; err != nil {
			return err
		}
		sec.SetRowsReturned(int64(len(got)))
		return nil
	})

	require.NoError(t, err)
	env.shutdown(t)
	env.verify(t, sec.Record(decisionOf(err), env.outbox(t, key), map[string]any{"queryNames": env.names.snapshot()[before:]}))
}

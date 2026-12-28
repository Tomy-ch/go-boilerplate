package driver_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gen/field"
	"gorm.io/gorm"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
)

// maxBinds は、1 つの文に結べる引数の上限です。
const maxBinds = 65535

type guardedOutbox struct {
	db   driver.DatabaseDriver
	sent []testkit.StatementRecord
	logs *observer.ObservedLogs
}

func newGuardedOutbox(t *testing.T) *guardedOutbox {
	t.Helper()

	logger, logs := logging.NewObservedTestLogger(t)
	g := &guardedOutbox{logs: logs}
	g.db = testkit.NewIsolatedSchema(t, "outbox", "idempotency_keys").
		Open(t, logger, func(r testkit.StatementRecord) { g.sent = append(g.sent, r) })
	return g
}

// insert は、行ごとに 5 つの列と extra を書く、1 つの文で rows 行を作ります。
func (g *guardedOutbox) insert(rows int, extra ...field.Expr) error {
	created := make([]*model.Outbox, rows)
	for i := range created {
		created[i] = &model.Outbox{
			AggregateType: "Resource", AggregateID: "p-1", EventType: "resource.created.v1",
			Payload: "{}", Headers: "{}", Status: "pending", DeliveryChannel: "http",
		}
	}
	o := query.Use(driver.Gorm(context.Background(), g.db)).Outbox
	columns := append([]field.Expr{o.AggregateType, o.AggregateID, o.EventType, o.Payload, o.DeliveryChannel}, extra...)
	return o.WithContext(context.Background()).Select(columns...).Create(created...)
}

// insertBinds は、送った INSERT ごとの引数の数を返します。
func (g *guardedOutbox) insertBinds() []any {
	var binds []any
	for _, entry := range g.logs.All() {
		fields := entry.ContextMap()
		if sql, _ := fields[logging.RawQueryKey].(string); strings.HasPrefix(sql, "INSERT") {
			binds = append(binds, fields[logging.QueryArgsCountKey])
		}
	}
	return binds
}

func (g *guardedOutbox) count(t *testing.T) int {
	t.Helper()

	var n int
	require.NoError(t, g.db.QueryRow(context.Background(), "SELECT count(*) FROM outbox").Scan(&n))
	return n
}

// requireUnchangedBy は、2 行ある outbox に write を当てても行が変わらないことを確かめ、送った文と、write のエラーを返します。
func (g *guardedOutbox) requireUnchangedBy(
	t *testing.T, write func(context.Context, *query.Query) error,
) ([]testkit.StatementRecord, error) {
	t.Helper()

	ctx := context.Background()
	require.NoError(t, g.insert(2))
	read := func() string {
		var rows string
		require.NoError(t, g.db.QueryRow(ctx, "SELECT jsonb_agg(to_jsonb(o) ORDER BY id)::text FROM outbox AS o").Scan(&rows))
		return rows
	}
	before := read()

	g.sent = nil
	err := write(ctx, query.Use(driver.Gorm(ctx, g.db)))
	sent := g.sent

	require.Equal(t, before, read())
	return sent, err
}

func TestGormDAOGuards(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が上限ちょうどの一括の作成は、すべての行を作る", func(t *testing.T) {
			t.Parallel()
			const rows = maxBinds / 5
			g := newGuardedOutbox(t)

			require.NoError(t, g.insert(rows))
			assert.Equal(t, []any{int64(maxBinds)}, g.insertBinds())
			assert.Equal(t, rows, g.count(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件の無い更新は、文を送らずに失敗する", func(t *testing.T) {
			t.Parallel()

			sent, err := newGuardedOutbox(t).requireUnchangedBy(t, func(ctx context.Context, q *query.Query) error {
				_, err := q.Outbox.WithContext(ctx).UpdateSimple(q.Outbox.Status.Value("dead"))
				return err
			})
			require.ErrorIs(t, err, gorm.ErrMissingWhereClause)
			assert.Empty(t, sent)
		})

		t.Run("条件の無い削除は、文を送らずに失敗する", func(t *testing.T) {
			t.Parallel()

			sent, err := newGuardedOutbox(t).requireUnchangedBy(t, func(ctx context.Context, q *query.Query) error {
				_, err := q.Outbox.WithContext(ctx).Delete()
				return err
			})
			require.ErrorIs(t, err, gorm.ErrMissingWhereClause)
			assert.Empty(t, sent)
		})

		t.Run("結合していない表の列を条件にした更新は、PostgreSQL が拒む", func(t *testing.T) {
			t.Parallel()

			_, err := newGuardedOutbox(t).requireUnchangedBy(t, func(ctx context.Context, q *query.Query) error {
				_, err := q.Outbox.WithContext(ctx).
					Where(q.Outbox.Status.Eq("pending"), q.IdempotencyKey.Scope.Neq("absent")).
					UpdateSimple(q.Outbox.Status.Value("dead"))
				return err
			})
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "42P01", pgErr.Code)
		})

		t.Run("引数が上限を 1 つ超える一括の作成は失敗し、1 行も作らない", func(t *testing.T) {
			t.Parallel()
			const rows = (maxBinds + 1) / 8
			g := newGuardedOutbox(t)
			o := query.Use(driver.Gorm(t.Context(), g.db)).Outbox

			err := g.insert(rows, o.Headers, o.Status, o.Attempts)
			require.ErrorContains(t, err, "65535 parameters")
			assert.Equal(t, []any{int64(maxBinds + 1)}, g.insertBinds())
			assert.Zero(t, g.count(t))
		})
	})
}

package driver_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
)

const (
	bindsPerRow = 5
	// maxRowsPerInsert は、1 つの文の引数の上限（65,535 個）をちょうど使い切る行数です。
	maxRowsPerInsert = 65535 / bindsPerRow
)

type guardedOutbox struct {
	db   driver.DatabaseDriver
	sent []testkit.StatementRecord
}

func newGuardedOutbox(t *testing.T) *guardedOutbox {
	t.Helper()

	g := &guardedOutbox{}
	g.db = testkit.NewIsolatedSchema(t, "outbox", "idempotency_keys").
		Open(t, logging.NewTestLogger(t), func(r testkit.StatementRecord) { g.sent = append(g.sent, r) })
	return g
}

func (g *guardedOutbox) insert(rows int) error {
	created := make([]*model.Outbox, rows)
	for i := range created {
		created[i] = &model.Outbox{
			AggregateType: "Resource", AggregateID: "p-1", EventType: "resource.created.v1",
			Payload: "{}", DeliveryChannel: "http",
		}
	}
	o := query.Use(driver.Gorm(context.Background(), g.db)).Outbox
	return o.WithContext(context.Background()).
		Select(o.AggregateType, o.AggregateID, o.EventType, o.Payload, o.DeliveryChannel).
		Create(created...)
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
			g := newGuardedOutbox(t)

			require.NoError(t, g.insert(maxRowsPerInsert))
			assert.Equal(t, maxRowsPerInsert, g.count(t))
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

		t.Run("引数が上限を超える一括の作成は失敗し、1 行も作らない", func(t *testing.T) {
			t.Parallel()
			g := newGuardedOutbox(t)

			require.ErrorContains(t, g.insert(maxRowsPerInsert+1), "65535 parameters")
			assert.Zero(t, g.count(t))
		})
	})
}

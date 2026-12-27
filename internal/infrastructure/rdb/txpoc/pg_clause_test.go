package txpoc_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	formGenClause = "gen+clause"
	keyScope      = "s1"
	otherScope    = "s2"
)

func nextSequence(ctx context.Context, db *gorm.DB, stream string) (int64, error) {
	q := query.Use(db)
	row := &model.RealtimeStreamSequence{StreamID: stream, LastSequence: 1}
	err := q.RealtimeStreamSequence.WithContext(ctx).Clauses(
		clause.OnConflict{
			Columns: []clause.Column{{Name: "stream_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"last_sequence": q.RealtimeStreamSequence.LastSequence.Add(1),
			}),
		},
		clause.Returning{Columns: []clause.Column{{Name: "last_sequence"}}},
	).Create(row)
	return row.LastSequence, err
}

// claimKey は、冪等キーを登録し、登録できたかを返します。同じ scope とキーの行があれば、何も入れずに false を返します。
func claimKey(ctx context.Context, db *gorm.DB, scope, key string) (bool, error) {
	q := query.Use(db)
	row := &model.IdempotencyKey{
		Scope: scope, IdempotencyKey: key, RequestMethod: "POST", RequestPath: "/samples", RequestFingerprint: []byte{1},
		Status: "claimed", ExpiresAt: time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC),
	}
	err := q.IdempotencyKey.WithContext(ctx).Omit(q.IdempotencyKey.ID, q.IdempotencyKey.CreatedAt).Clauses(
		clause.OnConflict{OnConstraint: "idempotency_keys_scope_key_unique", DoNothing: true},
		clause.Returning{Columns: []clause.Column{{Name: "id"}}},
	).Create(row)
	return row.ID != uuid.UUID{}, err
}

// createOwnerCart は、利用者のカートを作ります。既にあれば、その行をロックして返します。
func createOwnerCart(ctx context.Context, db *gorm.DB, id, owner uuid.UUID) (*model.Cart, error) {
	q := query.Use(db)
	row := &model.Cart{ID: id, UserID: &owner, ExpiresAt: time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)}
	err := q.Cart.WithContext(ctx).Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).Clauses(
		clause.OnConflict{
			OnConstraint: "carts_user_id_unique",
			DoUpdates: clause.Assignments(map[string]any{
				"user_id": clause.Column{Table: "excluded", Name: "user_id"},
			}),
		},
		clause.Returning{},
	).Create(row)
	return row, err
}

// lockProducts は、状態と分類を結合した商品を、ID の昇順でロックします。結合した相手の行はロックしません。
func lockProducts(ctx context.Context, db *gorm.DB, ids []uuid.UUID) ([]*model.Product, error) {
	q := query.Use(db)
	p, ps, pc := q.Product.As("p"), q.ProductStatus.As("ps"), q.ProductCategory.As("pc")
	return p.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).
		Select(p.ID, p.Name).
		Join(ps, p.StatusID.EqCol(ps.ID)).
		Join(pc, p.CategoryID.EqCol(pc.ID)).
		Where(p.ID.In(ids...)).
		Order(p.ID).Find()
}

func lockProductNowait(ctx context.Context, db *gorm.DB, id uuid.UUID) error {
	q := query.Use(db)
	_, err := q.Product.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Select(q.Product.ID).Where(q.Product.ID.Eq(id)).Take()
	return err
}

// claimOutbox は、送れる行を ID の昇順で limit 件までロックして返します。ほかの tx がロックした行は飛ばします。
// 同じ順序の鍵に、まだ送っていない前の番号があれば、後の番号は返しません。
func claimOutbox(ctx context.Context, db *gorm.DB, limit int) ([]*model.Outbox, error) {
	q := query.Use(db)
	o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
	return o.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}, Options: "SKIP LOCKED"}).
		Select(o.ID, o.MessageID, o.AggregateType, o.AggregateID, o.EventType, o.Payload, o.Headers, o.Attempts, o.CreatedAt).
		Where(o.Status.Eq("pending"), o.DeliveryChannel.Eq("http"), o.NextAttemptAt.LteCol(field.NewTime("", "").Now())).
		Not(gen.Exists(earlier.WithContext(ctx).Select(earlier.ID).Where(
			earlier.OrderingKey.EqCol(o.OrderingKey),
			earlier.OrderingSequence.LtCol(o.OrderingSequence),
			earlier.Status.Neq("published"),
		))).
		Order(o.ID).Limit(limit).Find()
}

func (e *pgEnv) inTx(ctx context.Context, fn func(context.Context, *gorm.DB) error) error {
	return e.mgr.Do(ctx, func(ctx context.Context) error {
		db, err := gormTx(ctx)
		if err != nil {
			return err
		}
		return fn(ctx, db)
	})
}

func TestPgPoCSequence(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の無いストリームでは 1 を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.recordSequence(t, "PG-Q01/first")
		})

		t.Run("1 の次は 2 を返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			require.NoError(t, env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
				_, err := nextSequence(ctx, db, "s1")
				return err
			}))
			require.Equal(t, int64(1), env.storedSequence(ctx, t, "s1"))
			env.recordSequence(t, "PG-Q01/second")
		})

		t.Run("先の tx が番号を持って未確定なら、確定まで待って次の番号を返す", func(t *testing.T) {
			t.Parallel()
			seen, w := contendSequence(t, nil)
			recordPg(t, "PG-Q01/concurrent", pgRecord(formGenClause, w, seen))
		})

		t.Run("先の tx が取り消されたら、その番号を使い直す", func(t *testing.T) {
			t.Parallel()
			seen, w := contendSequence(t, errPgRollback)
			recordPg(t, "PG-Q01/rollback", pgRecord(formGenClause, w, seen))
		})
	})
}

// contendSequence は、1 を採番した後、2 本の tx を重ねて採番します。1 本目は end で終わり、2 本目は確定します。
func contendSequence(t *testing.T, end error) (map[string]any, txpoc.PGWindow) {
	t.Helper()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
	testkit.HoldSuiteSerialization(t, env.admin)
	ctx, cancel := context.WithTimeout(context.Background(), copyWait)
	defer cancel()
	_, err := nextSequence(ctx, env.gorm(ctx, t), "s1")
	require.NoError(t, err)
	var one, two, inTx int64
	next := func(out *int64) func(context.Context, *gorm.DB) error {
		return func(ctx context.Context, db *gorm.DB) error {
			var err error
			if *out, err = nextSequence(ctx, db, "s1"); err != nil {
				return err
			}
			tx, err := ctxTx(ctx)
			if err != nil {
				return err
			}
			return tx.QueryRowContext(ctx, "SELECT last_sequence FROM realtime_stream_sequences WHERE stream_id = 's1'").Scan(&inTx)
		}
	}
	mark := env.tap.Mark()
	first := env.begin(ctx, t, end, next(&one))
	first.awaitWork(t)
	assert.Equal(t, one, inTx)
	assert.Equal(t, int64(1), env.storedSequence(ctx, t, "s1"))
	second := env.begin(ctx, t, nil, next(&two))
	seen := env.contention(ctx, t, first, second)
	require.ErrorIs(t, first.finish(t), end)
	require.NoError(t, second.finish(t))
	seen["first"], seen["second"] = one, two
	assert.Equal(t, two, env.storedSequence(ctx, t, "s1"))
	w := env.tap.Since(mark)
	env.checkOtherStream(ctx, t)
	return seen, w
}

// checkOtherStream は、別のストリームを 2 回採番し、1 から数えることと、s1 の番号が変わらないことを確かめます。
func (e *pgEnv) checkOtherStream(ctx context.Context, t *testing.T) {
	t.Helper()
	before := e.storedSequence(ctx, t, "s1")
	first, err := nextSequence(ctx, e.gorm(ctx, t), "s2")
	require.NoError(t, err)
	second, err := nextSequence(ctx, e.gorm(ctx, t), "s2")
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, []int64{first, second})
	assert.Equal(t, int64(2), e.storedSequence(ctx, t, "s2"))
	assert.Equal(t, before, e.storedSequence(ctx, t, "s1"))
}

func (e *pgEnv) recordSequence(t *testing.T, id string) {
	t.Helper()
	var got int64
	ref := rowRef{table: "realtime_stream_sequences", cond: "p.stream_id = $1", args: []any{"s1"}}
	ctx := context.Background()
	before, err := e.storedRow(ctx, ref)
	require.NoError(t, err)
	res := e.observeRow(t, ref, func(ctx context.Context, db *gorm.DB) error {
		var err error
		got, err = nextSequence(ctx, db, "s1")
		return err
	}, nil)
	assertCommitted(t, before, res)
	w := res.window
	recordPg(t, id, pgRecord(formGenClause, w, map[string]any{"sequence": got}))
	assert.Equal(t, got, e.storedSequence(ctx, t, "s1"))
	// 初回は、送る値も返る値も 1 なので、値だけでは RETURNING で受け取ったと言えない。
	returned := slices.IndexFunc(w.Events, func(e pgverify.Event) bool {
		return e.Kind == "result" && strings.HasPrefix(e.SQLShape, "INSERT") && e.RowsReturned != nil && *e.RowsReturned == 1
	})
	assert.NotEqual(t, -1, returned)
}

func (e *pgEnv) storedSequence(ctx context.Context, t *testing.T, stream string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, e.admin.QueryRow(ctx,
		"SELECT last_sequence FROM "+e.table("realtime_stream_sequences")+" WHERE stream_id = $1", stream).Scan(&n))
	return n
}

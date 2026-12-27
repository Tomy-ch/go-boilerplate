package txpoc_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// inTx は、fn を 1 つの tx で実行します。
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
			require.Equal(t, int64(1), env.storedSequence(t))
			env.recordSequence(t, "PG-Q01/second")
		})
	})
}

func (e *pgEnv) recordSequence(t *testing.T, id string) {
	t.Helper()
	var got int64
	mark := e.tap.Mark()
	require.NoError(t, e.inTx(context.Background(), func(ctx context.Context, db *gorm.DB) error {
		var err error
		got, err = nextSequence(ctx, db, "s1")
		return err
	}))
	w := e.tap.Since(mark)
	recordPg(t, id, pgRecord(formGenClause, w, map[string]any{"sequence": got}))
	assert.Equal(t, got, e.storedSequence(t))
	// 初回は、送る値も返る値も 1 なので、値だけでは RETURNING で受け取ったと言えない。
	returned := slices.IndexFunc(w.Events, func(e pgverify.Event) bool {
		return e.Kind == "result" && strings.HasPrefix(e.SQLShape, "INSERT") && e.RowsReturned != nil && *e.RowsReturned == 1
	})
	assert.NotEqual(t, -1, returned)
}

func (e *pgEnv) storedSequence(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT last_sequence FROM "+e.table("realtime_stream_sequences")+" WHERE stream_id = $1", "s1").Scan(&n))
	return n
}

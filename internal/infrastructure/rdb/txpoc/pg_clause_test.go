package txpoc_test

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const formGenClause = "gen+clause"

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
	recordPg(t, id, pgRecord(formGenClause, e.tap.Since(mark), map[string]any{"sequence": got}))
}

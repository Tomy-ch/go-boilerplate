package txpoc_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/internal/infrastructure/rdb/sqlc/gen"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bridgeScope = "txpoc"

var errBridgeInjected = xerrors.New("injected after both writes")

// oldDAO は、製品と同じ選び方で、古い DAO（sqlc）を返します。
func (e *pocEnv) oldDAO(ctx context.Context) *gen.Queries {
	return gen.New(driver.New(ctx, e.measured))
}

func (e *pocEnv) oldInsertOutbox(ctx context.Context, key string) error {
	_, err := e.oldDAO(ctx).InsertOutbox(ctx, &gen.InsertOutboxParams{
		AggregateType: "txpoc", AggregateID: key, EventType: "txpoc.v1",
		Payload: []byte("{}"), Headers: []byte("{}"), DeliveryChannel: "http",
	})
	return err
}

func (e *pocEnv) oldClaimKey(ctx context.Context, key string) error {
	_, err := e.oldDAO(ctx).ClaimIdempotencyKey(ctx, &gen.ClaimIdempotencyKeyParams{
		Scope: bridgeScope, IdempotencyKey: key, RequestMethod: "POST", RequestPath: "/txpoc",
		RequestFingerprint: []byte{0}, ExpiresAt: time.Now().Add(time.Hour),
	})
	return err
}

func newInsertOutbox(ctx context.Context, key string) error {
	db, err := gormTx(ctx)
	if err != nil {
		return err
	}
	return query.Use(db).Outbox.WithContext(ctx).Create(newOutboxModel(key, "http"))
}

func newClaimKey(ctx context.Context, key string) error {
	db, err := gormTx(ctx)
	if err != nil {
		return err
	}
	return query.Use(db).IdempotencyKey.WithContext(ctx).Create(&model.IdempotencyKey{
		Scope: bridgeScope, IdempotencyKey: key, RequestMethod: "POST", RequestPath: "/txpoc",
		RequestFingerprint: []byte{0}, Status: "claimed", ExpiresAt: time.Now().Add(time.Hour),
	})
}

func (e *pocEnv) requireBoth(t *testing.T, key string, want int) {
	t.Helper()
	assert.Equal(t, want, e.outboxRows(t, key))
	assert.Equal(t, want, e.idempotencyRows(t, key))
}

// requireUnusable は、終わった ctx では古い DAO が want を返し、文を 1 つも送らないことを確かめます。
func (e *pocEnv) requireUnusable(t *testing.T, ended context.Context, key string, want error) {
	t.Helper()
	before := len(e.relay.Events())
	require.ErrorIs(t, e.oldInsertOutbox(ended, key), want)
	assert.Len(t, e.relay.Events(), before)
}

func TestBridgeSharedTx(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新旧の DAO は同じ接続・同じ tx で動き、互いの未確定の行を読める", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				require.NoError(t, newClaimKey(ctx, key))

				db, err := gormTx(ctx)
				require.NoError(t, err)
				o := query.Use(db).Outbox
				seenByNew, err := o.WithContext(ctx).Where(o.AggregateID.Eq(key)).Count()
				require.NoError(t, err)
				assert.Equal(t, int64(1), seenByNew)

				seenByOld, err := e.oldDAO(ctx).GetIdempotencyKey(ctx, &gen.GetIdempotencyKeyParams{
					Scope: bridgeScope, IdempotencyKey: key,
				})
				require.NoError(t, err)
				assert.Equal(t, "claimed", seenByOld.Status)

				e.requireBoth(t, key, 0)

				const identity = "SELECT pg_backend_pid(), pg_current_xact_id()::text"
				var oldPID, newPID int
				var oldXact, newXact string
				require.NoError(t, driver.New(ctx, e.measured).QueryRow(ctx, identity).Scan(&oldPID, &oldXact))
				require.NoError(t, db.WithContext(ctx).Raw(identity).Row().Scan(&newPID, &newXact))
				assert.Equal(t, newPID, oldPID)
				assert.Equal(t, newXact, oldXact)
				return nil
			})))
			e.requireBoth(t, key, 1)
		})

		t.Run("新しい DAO の後に古い DAO が書いても、一緒に確定する", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				return xerrors.Join(newInsertOutbox(ctx, key), e.oldClaimKey(ctx, key))
			})))
			e.requireBoth(t, key, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古い DAO の後に新しい DAO が失敗すると、両方消える", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			err := e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, e.oldClaimKey(ctx, key))
				require.NoError(t, newInsertOutbox(ctx, key))
				err := newClaimKey(ctx, key)
				requireSQLState(t, err, "23505")
				return err
			}))
			require.Error(t, err)
			e.requireBoth(t, key, 0)
		})

		t.Run("新しい DAO の後に古い DAO が失敗すると、両方消える", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			err := e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, newInsertOutbox(ctx, key))
				require.NoError(t, e.oldClaimKey(ctx, key))
				_, err := driver.New(ctx, e.measured).Exec(ctx, "SELECT 1 / 0")
				requireSQLState(t, err, "22012")
				return err
			}))
			require.Error(t, err)
			e.requireBoth(t, key, 0)
		})

		t.Run("両方書けた後に親が取り消されたら、fn が nil を返しても COMMIT を送らず、両方消える", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := e.mgr.Do(ctx, txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				require.NoError(t, newClaimKey(ctx, key))
				cancel()
				return nil
			}))
			require.Error(t, err)
			assert.Zero(t, e.relay.Counts().Commit)
			e.requireBoth(t, key, 0)
		})
	})
}

func TestBridgeAfterTx(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確定した後の ctx では、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			var ended context.Context
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				ended = ctx
				return e.oldInsertOutbox(ctx, key)
			})))
			e.requireUnusable(t, ended, key, sql.ErrConnDone)
			assert.Equal(t, 1, e.outboxRows(t, key))
		})

		t.Run("取り消した後の ctx では、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			var ended context.Context
			require.ErrorIs(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				ended = ctx
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				return errBridgeInjected
			})), errBridgeInjected)
			e.requireUnusable(t, ended, key, sql.ErrConnDone)
			assert.Zero(t, e.outboxRows(t, key))
		})

		t.Run("接続を返す前でも、fn が戻った後の ctx では SQL を送らない", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			require.NoError(t, e.mgr.Do(context.Background(), func(ctx context.Context) error {
				var ended context.Context
				require.NoError(t, txpoc.Bridged(func(ctx context.Context) error {
					ended = ctx
					return e.oldInsertOutbox(ctx, key)
				})(ctx))
				e.requireUnusable(t, ended, key, driver.ErrBridgeEnded)
				return nil
			}))
			assert.Equal(t, 1, e.outboxRows(t, key))
		})

		t.Run("再試行の後は、前の試行の ctx では送らず、2 回目の行だけが残る", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			attempts := []context.Context{}
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				attempts = append(attempts, ctx)
				require.NoError(t, newClaimKey(ctx, key))
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				if len(attempts) == 2 {
					e.requireUnusable(t, attempts[0], key, sql.ErrConnDone)
					return nil
				}
				_, err := driver.New(ctx, e.measured).Exec(ctx, "DO $$ BEGIN RAISE EXCEPTION 'injected' USING ERRCODE = '40001'; END $$")
				return err
			})))
			assert.Len(t, attempts, 2)
			e.requireBoth(t, key, 1)
		})
	})
}

func TestBridgeOpenRows(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GORM の行が開いていれば古い DAO を断り、その行は最後まで読め、同じ tx で続けて確定できる", func(t *testing.T) {
			t.Parallel()

			e := newPocEnv(t, envOptions{})
			key := uniqueKey(t)
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, newInsertOutbox(ctx, key))
				require.NoError(t, newInsertOutbox(ctx, key))
				require.NoError(t, newInsertOutbox(ctx, key))

				db, err := gormTx(ctx)
				require.NoError(t, err)
				rows, err := db.WithContext(ctx).Model(&model.Outbox{}).Where("aggregate_id = ?", key).Rows()
				require.NoError(t, err)
				defer func() { _ = rows.Close() }()
				require.True(t, rows.Next())

				require.ErrorIs(t, e.oldInsertOutbox(ctx, key), driver.ErrBridgeRowsOpen)

				read := 1
				for rows.Next() {
					read++
				}
				require.NoError(t, rows.Err())
				require.NoError(t, rows.Close())
				assert.Equal(t, 3, read)

				return e.oldInsertOutbox(ctx, key)
			})))
			assert.Equal(t, 4, e.outboxRows(t, key))
		})
	})
}

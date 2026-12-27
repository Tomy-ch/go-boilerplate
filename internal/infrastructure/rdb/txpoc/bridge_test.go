package txpoc_test

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/query"
	"go-boilerplate/internal/infrastructure/rdb/sqlc/gen"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	bridgeScope = "txpoc"

	claimConstraint = "idempotency_keys_scope_key_unique"
)

var errBridgeInjected = xerrors.New("injected after both writes")

// newBridgeEnv は、古い DAO の文が名前で指す制約を、写した表でも元と同じ名前にします。
// 表の写しでは、制約の名前が PostgreSQL の既定の形に変わります。
func newBridgeEnv(t *testing.T, opts envOptions) *pocEnv {
	t.Helper()
	ctx := context.Background()
	e := newPocEnv(t, opts)
	table := e.table("idempotency_keys")
	var copied string
	require.NoError(t, e.admin.QueryRow(ctx,
		"SELECT conname FROM pg_constraint WHERE contype = 'u' AND conrelid = $1::text::regclass", table).Scan(&copied))
	_, err := e.admin.Exec(ctx, "ALTER TABLE "+table+" RENAME CONSTRAINT "+pgx.Identifier{copied}.Sanitize()+" TO "+claimConstraint)
	require.NoError(t, err)
	return e
}

// failInsertWith40001 は、aggregateID の outbox の行を入れる文を 40001 で失敗させます。
func (e *pocEnv) failInsertWith40001(t *testing.T, aggregateID string) {
	t.Helper()
	fn := e.table("raise_40001")
	for _, stmt := range []string{
		"CREATE FUNCTION " + fn + "() RETURNS trigger LANGUAGE plpgsql AS " +
			"$$ BEGIN RAISE EXCEPTION 'injected' USING ERRCODE = '40001'; END $$",
		"CREATE TRIGGER raise_40001 BEFORE INSERT ON " + e.table("outbox") +
			" FOR EACH ROW WHEN (NEW.aggregate_id = '" + aggregateID + "') EXECUTE FUNCTION " + fn + "()",
	} {
		_, err := e.admin.Exec(context.Background(), stmt)
		require.NoError(t, err)
	}
}

func (e *pocEnv) oldDAO(ctx context.Context) *gen.Queries {
	return gen.New(driver.New(ctx, e.measured))
}

func (e *pocEnv) oldInsertOutbox(ctx context.Context, key string) error {
	return insertOutboxBy(ctx, e.oldDAO(ctx), key)
}

func insertOutboxBy(ctx context.Context, dao *gen.Queries, key string) error {
	_, err := dao.InsertOutbox(ctx, &gen.InsertOutboxParams{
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

func (e *pocEnv) requireUnseen(ctx context.Context, t *testing.T, key string) {
	t.Helper()
	var n int
	require.NoError(t, e.admin.QueryRow(ctx,
		"SELECT (SELECT count(*) FROM "+e.table("outbox")+" WHERE aggregate_id = $1)"+
			" + (SELECT count(*) FROM "+e.table("idempotency_keys")+" WHERE idempotency_key = $1)", key).Scan(&n))
	assert.Zero(t, n)
}

// requireUnusable には、有効な ctx を渡します。ctx の取り消しで断られた場合と区別するためです。
func (e *pocEnv) requireUnusable(ctx context.Context, t *testing.T, ended func() *gen.Queries, key string) {
	t.Helper()
	before := len(e.relay.Events())
	require.ErrorIs(t, insertOutboxBy(ctx, ended(), key), driver.ErrBridgeEnded)
	assert.Len(t, e.relay.Events(), before)
}

func TestBridgeSharedTx(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新旧の DAO は同じ接続・同じ tx で動き、互いの未確定の行を読める", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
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

				e.requireUnseen(ctx, t, key)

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

			e := newBridgeEnv(t, envOptions{})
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

			e := newBridgeEnv(t, envOptions{})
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

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			err := e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, newInsertOutbox(ctx, key))
				require.NoError(t, e.oldClaimKey(ctx, key))
				_, err := e.oldDAO(ctx).InsertOutbox(ctx, &gen.InsertOutboxParams{
					AggregateType: "txpoc", AggregateID: key, EventType: "txpoc.v1",
					Payload: []byte("{"), Headers: []byte("{}"), DeliveryChannel: "http",
				})
				requireSQLState(t, err, "22P02")
				return err
			}))
			require.Error(t, err)
			e.requireBoth(t, key, 0)
		})

		t.Run("古い DAO で outbox、新しい DAO でキーを書いた後に古い DAO が失敗しても、両方消える", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{maxAttempts: 1})
			key, failing := uniqueKey(t), uniqueKey(t)
			e.failInsertWith40001(t, failing)
			err := e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				require.NoError(t, newClaimKey(ctx, key))
				return e.oldInsertOutbox(ctx, failing)
			}))
			requireSQLState(t, err, "40001")
			e.requireBoth(t, key, 0)
		})

		t.Run("両方書けた後に親が取り消されたら、fn が nil を返しても COMMIT を送らず、両方消える", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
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

		t.Run("新しい DAO の後に古い DAO が書いた場合も、親が取り消されたら COMMIT を送らず、両方消える", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := e.mgr.Do(ctx, txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, newInsertOutbox(ctx, key))
				require.NoError(t, e.oldClaimKey(ctx, key))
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

		t.Run("確定した後の古い DAO は、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			var ended func() *gen.Queries
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				ended = func() *gen.Queries { return e.oldDAO(ctx) }
				return e.oldInsertOutbox(ctx, key)
			})))
			e.requireUnusable(context.Background(), t, ended, key)
			assert.Equal(t, 1, e.outboxRows(t, key))
		})

		t.Run("取り消した後の古い DAO は、SQL を送らない", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			var ended func() *gen.Queries
			require.ErrorIs(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				ended = func() *gen.Queries { return e.oldDAO(ctx) }
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				return errBridgeInjected
			})), errBridgeInjected)
			e.requireUnusable(context.Background(), t, ended, key)
			assert.Zero(t, e.outboxRows(t, key))
		})

		t.Run("接続を返す前でも、fn が戻った後の古い DAO は SQL を送らない", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			require.NoError(t, e.mgr.Do(context.Background(), func(ctx context.Context) error {
				var ended func() *gen.Queries
				require.NoError(t, txpoc.Bridged(func(ctx context.Context) error {
					ended = func() *gen.Queries { return e.oldDAO(ctx) }
					return e.oldInsertOutbox(ctx, key)
				})(ctx))
				e.requireUnusable(ctx, t, ended, key)
				return nil
			}))
			assert.Equal(t, 1, e.outboxRows(t, key))
		})

		t.Run("再試行の後は、前の試行の古い DAO は送らず、2 回目の行だけが残る", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			first, second, failing := uniqueKey(t), uniqueKey(t), uniqueKey(t)
			e.failInsertWith40001(t, failing)
			attempts := []func() *gen.Queries{}
			require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				attempts = append(attempts, func() *gen.Queries { return e.oldDAO(ctx) })
				require.NoError(t, newClaimKey(ctx, key))
				if len(attempts) == 2 {
					require.NoError(t, e.oldInsertOutbox(ctx, second))
					e.requireUnusable(ctx, t, attempts[0], key)
					return nil
				}
				require.NoError(t, e.oldInsertOutbox(ctx, first))
				err := e.oldInsertOutbox(ctx, failing)
				requireSQLState(t, err, "40001")
				return err
			})))
			assert.Len(t, attempts, 2)
			assert.Equal(t, 1, e.idempotencyRows(t, key))
			assert.Zero(t, e.outboxRows(t, first))
			assert.Equal(t, 1, e.outboxRows(t, second))
		})
	})
}

func TestBridgeOpenRows(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GORM の行が開いていれば古い DAO を断り、その行は最後まで読め、同じ tx で続けて確定できる", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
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

func TestBridgeFailedTx(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい DAO の制約違反の後は古い DAO も 25P02 になり、握りつぶして確定しようとするとエラーで、行は残らない", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{})
			key := uniqueKey(t)
			err := e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, e.oldInsertOutbox(ctx, key))
				require.NoError(t, newClaimKey(ctx, key))
				requireSQLState(t, newClaimKey(ctx, key), "23505")
				requireSQLState(t, e.oldInsertOutbox(ctx, key), "25P02")
				return nil
			}))
			require.Error(t, err)
			e.requireBoth(t, key, 0)
		})
	})
}

func TestBridgeLock(t *testing.T) {
	t.Parallel()

	const (
		lockNoWait     = "SELECT id FROM outbox WHERE aggregate_id = $1 FOR UPDATE NOWAIT"
		lockSkipLocked = "SELECT id FROM outbox WHERE aggregate_id = $1 FOR UPDATE SKIP LOCKED"
	)

	requireHeld := func(t *testing.T, hold func(ctx context.Context, e *pocEnv, key string) error) {
		t.Helper()
		e := newBridgeEnv(t, envOptions{})
		key := uniqueKey(t)
		require.NoError(t, e.oldInsertOutbox(context.Background(), key))

		var id int64
		require.NoError(t, e.mgr.Do(context.Background(), txpoc.Bridged(func(ctx context.Context) error {
			require.NoError(t, hold(ctx, e, key))
			requireSQLState(t, e.measured.QueryRow(ctx, lockNoWait, key).Scan(&id), "55P03")
			require.ErrorIs(t, e.measured.QueryRow(ctx, lockSkipLocked, key).Scan(&id), pgx.ErrNoRows)
			return nil
		})))
		require.NoError(t, e.measured.QueryRow(context.Background(), lockNoWait, key).Scan(&id))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古い DAO が SKIP LOCKED で取った行のロックは、tx の終わりまで続く", func(t *testing.T) {
			t.Parallel()

			requireHeld(t, func(ctx context.Context, e *pocEnv, _ string) error {
				claimed, err := e.oldDAO(ctx).ClaimPendingOutbox(ctx, &gen.ClaimPendingOutboxParams{DeliveryChannel: "http", Limit: 10})
				assert.Len(t, claimed, 1)
				return err
			})
		})

		t.Run("橋渡しの FOR UPDATE で取った行のロックは、tx の終わりまで続く", func(t *testing.T) {
			t.Parallel()

			requireHeld(t, func(ctx context.Context, e *pocEnv, key string) error {
				var id int64
				return driver.New(ctx, e.measured).
					QueryRow(ctx, "SELECT id FROM outbox WHERE aggregate_id = $1 FOR UPDATE", key).Scan(&id)
			})
		})
	})
}

func TestBridgeSingleConn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pool の上限が 1 本でも、入れ子の Do を含む混ざった tx が、1 本の接続だけで終わる", func(t *testing.T) {
			t.Parallel()

			e := newBridgeEnv(t, envOptions{maxConns: 1})
			outer, inner := uniqueKey(t), uniqueKey(t)
			acquired := e.measured.Stats().AcquireCount()
			ctx, cancel := context.WithTimeout(context.Background(), bridgeFaultLimit)
			defer cancel()
			require.NoError(t, e.mgr.Do(ctx, txpoc.Bridged(func(ctx context.Context) error {
				require.NoError(t, e.oldInsertOutbox(ctx, outer))
				require.NoError(t, e.mgr.Do(ctx, txpoc.Bridged(func(ctx context.Context) error {
					return xerrors.Join(newInsertOutbox(ctx, inner), e.oldClaimKey(ctx, inner))
				})))
				return e.oldClaimKey(ctx, outer)
			})))
			assert.Equal(t, acquired+1, e.measured.Stats().AcquireCount())
			assert.Zero(t, e.acquiredConns())
			e.requireBoth(t, outer, 1)
			e.requireBoth(t, inner, 1)
		})
	})
}

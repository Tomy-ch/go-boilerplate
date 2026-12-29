package realtime

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	realtimebndry "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 生成したモデルには、システムの列の xmin が無い。
const countOwnRowsSQL = `SELECT
	(SELECT count(*) FROM realtime_stream_sequences WHERE stream_id = $1 AND xmin = pg_current_xact_id()::xid)
	+ (SELECT count(*) FROM idempotency_keys WHERE scope = $2 AND xmin = pg_current_xact_id()::xid)`

// errHolderRollback は、採番した tx を取り消すための sentinel です。
var errHolderRollback = xerrors.New("rollback holder tx for test")

// newTestAllocator は、共有テストDB上の allocator と tx 直列化ランナーを組み立てるテストヘルパーです。
func newTestAllocator(t *testing.T) (*allocator, testkit.TransactionRunner) {
	t.Helper()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	return &allocator{tracer: lt, db: testDB}, txm
}

// newAllocatorWithoutTables は、表が 1 つも無い専用スキーマにつながる allocator を作ります。
func newAllocatorWithoutTables(t *testing.T) *allocator {
	t.Helper()

	db := testkit.NewIsolatedSchema(t).Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	return &allocator{tracer: observability.NewMockInfraLayerTracer(t), db: db}
}

func requireUndefinedTable(t *testing.T, err error) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorIs(t, err, apperror.ErrInternal)
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "42P01", pgErr.Code)
}

// canceledContext は、キャンセル済みの context を返すテストヘルパーです。
func canceledContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestNewSequenceAllocator(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &allocator{
		tracer: tf.Infra(),
		db:     testDB,
	}

	assert.Equal(t, expected, NewSequenceAllocator(testDB, tf))
}

func Test_allocator_Allocate(t *testing.T) {
	t.Parallel()

	a, txm := newTestAllocator(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未採番のストリームは1から始まる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				seq, err := a.Allocate(ctx, "stream-allocate-first")
				require.NoError(t, err)
				assert.Equal(t, realtimebndry.Sequence(1), seq)
			})
		})

		t.Run("同一ストリームでは gap なく 1 ずつ進む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const streamID = realtimebndry.StreamID("stream-allocate-increment")
				for want := range 3 {
					seq, err := a.Allocate(ctx, streamID)
					require.NoError(t, err)
					assert.Equal(t, realtimebndry.Sequence(want+1), seq)
				}
			})
		})

		t.Run("別ストリームの採番は互いに影響しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first, err := a.Allocate(ctx, "stream-allocate-a")
				require.NoError(t, err)
				second, err := a.Allocate(ctx, "stream-allocate-b")
				require.NoError(t, err)

				assert.Equal(t, realtimebndry.Sequence(1), first)
				assert.Equal(t, realtimebndry.Sequence(1), second)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeAllocator(t, func(ctx context.Context, a *allocator) error {
				_, err := a.Allocate(ctx, "stream-allocate-observed")
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "AllocateStreamSequence", Status: "success"}}, queries)
		})

		t.Run("ほかの書き込みと同じ tx で確定し、一緒に取り消される", func(t *testing.T) {
			t.Parallel()

			assertAllocatedWithOtherWrites(t)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := a.Allocate(canceledContext(t), "stream-allocate-canceled")
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

// assertAllocatedWithOtherWrites は、採番と冪等性キーの行の書き込みが、1 つの tx に入ることを確かめます。
// savepoint の中で書いた行の xmin は、tx の番号と一致しません。
func assertAllocatedWithOtherWrites(t *testing.T) {
	t.Helper()

	const id = "stream-allocate-with-other-writes"
	a, txm := newConcurrentAllocator(t, id)
	t.Cleanup(func() {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, a.db))
		_, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.delete_idempotency_keys")).
			Where(q.IdempotencyKey.Scope.Eq(id)).
			Delete()
		require.NoError(t, err)
	})
	write := func(outcome error) error {
		return txm.Do(context.Background(), func(ctx context.Context) error {
			if _, err := a.Allocate(ctx, id); err != nil {
				return err
			}
			q := query.Use(driver.Gorm(ctx, a.db))
			if err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.insert_idempotency_key")).
				Omit(q.IdempotencyKey.ID, q.IdempotencyKey.CreatedAt).
				Create(&model.IdempotencyKey{
					Scope: id, IdempotencyKey: "key-1", RequestMethod: "POST", RequestPath: "/",
					RequestFingerprint: []byte("fingerprint"), Status: "claimed", ExpiresAt: time.Now().Add(time.Hour),
				}); err != nil {
				return err
			}
			var ownRows int
			if err := driver.Gorm(driver.WithQueryName(ctx, "test.count_own_rows"), a.db).
				Raw(countOwnRowsSQL, id, id).Scan(&ownRows).Error; err != nil {
				return err
			}
			assert.Equal(t, 2, ownRows)
			return outcome
		})
	}
	count := func() (int64, int64) {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, a.db))
		streams, err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "test.count_sequences")).
			Where(q.RealtimeStreamSequence.StreamID.Eq(id)).
			Count()
		require.NoError(t, err)
		keys, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.count_idempotency_keys")).
			Where(q.IdempotencyKey.Scope.Eq(id)).
			Count()
		require.NoError(t, err)
		return streams, keys
	}

	require.ErrorIs(t, write(errHolderRollback), errHolderRollback)
	streams, keys := count()
	assert.Zero(t, streams)
	assert.Zero(t, keys)

	require.NoError(t, write(nil))
	streams, keys = count()
	assert.Equal(t, int64(1), streams)
	assert.Equal(t, int64(1), keys)
}

// observeAllocator は、取り消す tx の中で call を呼び、送った文を返します。
func observeAllocator(t *testing.T, call func(context.Context, *allocator) error) []testkit.ObservedQuery {
	t.Helper()

	var queries []testkit.ObservedQuery
	db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	err := txm.Do(context.Background(), func(ctx context.Context) error {
		require.NoError(t, call(ctx, &allocator{tracer: observability.NewMockInfraLayerTracer(t), db: db}))
		return errHolderRollback
	})
	require.ErrorIs(t, err, errHolderRollback)
	return queries
}

func Test_allocator_Current(t *testing.T) {
	t.Parallel()

	a, txm := newTestAllocator(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("採番済みのストリームは現在位置とok=trueを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const streamID = realtimebndry.StreamID("stream-current-allocated")
				_, err := a.Allocate(ctx, streamID)
				require.NoError(t, err)
				_, err = a.Allocate(ctx, streamID)
				require.NoError(t, err)

				seq, ok, err := a.Current(ctx, streamID)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.Equal(t, realtimebndry.Sequence(2), seq)
			})
		})

		t.Run("未採番のストリームはok=falseを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := a.Allocate(ctx, "stream-current-other")
				require.NoError(t, err)

				seq, ok, err := a.Current(ctx, "stream-current-unallocated")
				require.NoError(t, err)
				assert.False(t, ok)
				assert.Equal(t, realtimebndry.Sequence(0), seq)
			})
		})

		t.Run("1 つの文を決まった名前で送り、未採番でも成功として計測に残す", func(t *testing.T) {
			t.Parallel()

			queries := observeAllocator(t, func(ctx context.Context, a *allocator) error {
				_, _, err := a.Current(ctx, "stream-current-observed")
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "CurrentStreamSequence", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB のエラーは、未採番にせず、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			seq, ok, err := newAllocatorWithoutTables(t).Current(t.Context(), "stream-current-undefined-table")
			assert.False(t, ok)
			assert.Zero(t, seq)
			requireUndefinedTable(t, err)
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, _, err := a.Current(canceledContext(t), "stream-current-canceled")
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

// Test_allocator_Allocate_concurrentSerialization は、2 つのトランザクションの採番が重なるときの
// 番号と待ちを検証します。
//
// testkit の WithinTx は全 tx を直列化して競合を再現できないため、newConcurrentAllocator で 2 tx を並行させます。
//
//nolint:paralleltest // commit した fixture が他テストと衝突しないよう非並列にする
func Test_allocator_Allocate_concurrentSerialization(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("先の採番が確定すると、待っていた採番は次の番号になる", func(t *testing.T) {
			assert.Equal(t, realtimebndry.Sequence(2), allocateWhileHeld(t, "stream-allocate-after-commit", nil))
		})

		t.Run("先の採番が取り消されると、待っていた採番は同じ番号になる", func(t *testing.T) {
			assert.Equal(t, realtimebndry.Sequence(1), allocateWhileHeld(t, "stream-allocate-after-rollback", errHolderRollback))
		})

		t.Run("別のストリームの採番は、先の採番の確定を待たない", func(t *testing.T) {
			a, txm := newConcurrentAllocator(t, "stream-allocate-held", "stream-allocate-other")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var other realtimebndry.Sequence
			require.NoError(t, txm.Do(ctx, func(held context.Context) error {
				if _, err := a.Allocate(held, "stream-allocate-held"); err != nil {
					return err
				}
				return txm.Do(ctx, func(ctx context.Context) error {
					var err error
					other, err = a.Allocate(ctx, "stream-allocate-other")
					return err
				})
			}))
			assert.Equal(t, realtimebndry.Sequence(1), other)
		})
	})
}

// newConcurrentAllocator は、commit する allocator と tx の管理を返し、streamIDs の行を後始末で消します。
func newConcurrentAllocator(t *testing.T, streamIDs ...string) (*allocator, tx.Manager) {
	t.Helper()

	testDB := testkit.NewTestDB(t)
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	t.Cleanup(func() {
		require.NoError(t, deleteSequences(context.Background(), testDB, streamIDs...))
	})
	return &allocator{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}, txm
}

func deleteSequences(ctx context.Context, db driver.DatabaseDriver, streamIDs ...string) error {
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "test.delete_sequences")).
		Where(q.RealtimeStreamSequence.StreamID.In(streamIDs...)).
		Delete()
	return err
}

// allocateWhileHeld は、採番した tx を、同じストリームの採番が待ち始めるまで保ってから outcome で終え、
// 待っていた側の番号を返します。
func allocateWhileHeld(t *testing.T, streamID realtimebndry.StreamID, outcome error) realtimebndry.Sequence {
	t.Helper()

	a, txm := newConcurrentAllocator(t, streamID.String())
	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pid, ended := make(chan int, 1), make(chan struct{})
	var (
		waited    realtimebndry.Sequence
		waiterErr error
	)
	waiter := func() {
		defer close(ended)
		waiterErr = txm.Do(base, func(ctx context.Context) error {
			if err := testkit.SendBackendPID(ctx, a.db, pid); err != nil {
				return err
			}
			var err error
			waited, err = a.Allocate(ctx, streamID)
			return err
		})
	}

	started := false
	holderErr := txm.Do(base, func(ctx context.Context) error {
		seq, err := a.Allocate(ctx, streamID)
		if err != nil {
			return err
		}
		if seq != realtimebndry.Sequence(1) {
			return xerrors.New(fmt.Sprintf("holder: expected sequence 1, got %d", seq))
		}
		started = true
		go waiter()
		if err := testkit.WaitUntilBlocked(ctx, a.db, pid, ended); err != nil {
			return err
		}
		return outcome
	})
	if started {
		<-ended
	}
	require.ErrorIs(t, holderErr, outcome)
	require.NoError(t, waiterErr)
	return waited
}

// Test_allocator_Current_excludesUncommittedAllocation は、History の cursor が完全な prefix である
// ことを固定します。Current が未コミットの採番まで返すと、cursor 以下に未コミットの位置が混じり、
// after=cursor で繋ぎ直した接続がその位置を取りこぼします
// （親 issue の受入基準「History 取得と SSE 接続の間の event を取りこぼさない」の前半）。
//
//nolint:paralleltest // commit した fixture が他テストと衝突しないよう非並列にする
func Test_allocator_Current_excludesUncommittedAllocation(t *testing.T) {
	testDB := testkit.NewTestDB(t)
	a := &allocator{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

	const streamID = realtimebndry.StreamID("stream-current-uncommitted")

	t.Cleanup(func() {
		_ = txm.Do(context.Background(), func(ctx context.Context) error {
			return deleteSequences(ctx, testDB, streamID.String())
		})
	})

	require.NoError(t, txm.Do(context.Background(), func(ctx context.Context) error {
		_, err := a.Allocate(ctx, streamID)
		return err
	}))

	allocated := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)

	var once sync.Once
	rel := func() { once.Do(func() { close(release) }) }
	t.Cleanup(rel)

	go func() {
		holderDone <- txm.Do(context.Background(), func(ctx context.Context) error {
			seq, err := a.Allocate(ctx, streamID)
			if err != nil {
				return err
			}
			if seq != realtimebndry.Sequence(2) {
				return xerrors.New(fmt.Sprintf("holder: expected sequence 2, got %d", seq))
			}
			close(allocated)
			<-release
			return nil
		})
	}()

	select {
	case <-allocated:
	case err := <-holderDone:
		require.NoError(t, err, "保持側 tx が採番前に失敗した")
		return
	}

	held, ok, err := a.Current(context.Background(), streamID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, realtimebndry.Sequence(1), held, "未コミットの採番が cursor に見えている")

	rel()
	require.NoError(t, <-holderDone)

	after, ok, err := a.Current(context.Background(), streamID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, realtimebndry.Sequence(2), after)
}

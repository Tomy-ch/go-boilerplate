package product

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	domainproduct "go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readCompletionGracePeriod は、ロックを待たされていないことを確認するために読み取りへ与える時間です。
// 高負荷でこの時間内に完了しない場合は「待たされた」側へ倒れるため、偽陰性の方向にだけ振れます。
const (
	readCompletionGracePeriod = 3 * time.Second

	// raceBlockedGracePeriod は、後続役が先行役のロック解放を待たされていることを確認するために待つ時間です。
	// 待たされた事実は、後続役がロックを取れた時刻が先行役の解放より後であることでも確かめます。
	// 最終状態の一致だけを見ると、ロックが外れていても後続役の往復がこの時間を超えれば同じ観測になり、
	// 退行を見逃します。所要時間そのものを閾値と比べないのは、後続役の計測開始が先行役の待機開始より
	// 遅れるぶん、ロックが効いていても閾値を下回るためです。
	// 高負荷でこの時間内に完了しない場合も「まだ完了していない」側へ倒れるため、負荷は偽陽性を生みません。
	raceBlockedGracePeriod = 300 * time.Millisecond

	// lockWaitDeadline は、後続役がロック待ちに入るのを待つ上限です。
	lockWaitDeadline = 10 * time.Second

	// lockWaitPollInterval は、ロック待ちを確かめる間隔です。
	lockWaitPollInterval = 10 * time.Millisecond
)

// errWaiterNotBlocked は、後続役が先行役のロックを待たなかったことを表す番兵です。
var errWaiterNotBlocked = xerrors.New("waiter was not blocked by holder tx")

// errRollbackHolderTx は、ロック保持役の tx をロールバックさせるための番兵です。
var errRollbackHolderTx = xerrors.New("rollback holder tx")

// waitUntilBlockedByCurrentTx は、pid の接続が db のトランザクションのロックを待つまで待機します。
// 期限までに待ち始めなければ errWaiterNotBlocked を返します。
func waitUntilBlockedByCurrentTx(ctx context.Context, db driver.DBTX, pid int) error {
	deadline := time.Now().Add(lockWaitDeadline)
	for time.Now().Before(deadline) {
		var blocked bool
		if err := db.QueryRow(ctx, "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return nil
		}
		time.Sleep(lockWaitPollInterval)
	}

	return errWaiterNotBlocked
}

// Test_findByIDsDoesNotWaitForRowLocks は、FindByIDs が悲観ロックを取らないことを実 DB の 2 トランザクションで
// 検証します。カートの再評価は表示のたびに走るため、ここでロックを取ると表示が購入と商品行を奪い合います。
//
// tx を 2 本同時に生かす必要があるため testkit.WithinTx（tx 1 本 + ロールバック）では表現できません。
// 保持役へ実際にロックを取らせる必要から、検証用商品は後始末で物理削除します。
func Test_findByIDsDoesNotWaitForRowLocks(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	newTxManager := func() tx.Manager {
		return driver.NewTransactionManager(
			testDB,
			config.NewDatabaseConfig(config.MockConfigForTest(t)),
			logging.NewTestLogger(t),
			system.NewSleeper(),
		)
	}

	ctx := context.Background()
	targetID := "cccccccc-0000-4000-8003-000000000001"
	targetUUID := mustParse(t, targetID)
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	insertProduct(ctx, t, driver.New(ctx, testDB), targetID,
		probeKeyword+"-FINDS-RACE", nil, 1999, statusInStock, categoryElectronics, &published)
	t.Cleanup(func() {
		_, cleanupErr := driver.New(ctx, testDB).Exec(ctx, "DELETE FROM products WHERE id = $1", targetID)
		require.NoError(t, cleanupErr)
	})

	var (
		lockHeld  = make(chan struct{})
		release   = make(chan struct{})
		readDone  = make(chan struct{})
		holderEnd = make(chan struct{})
	)

	var (
		read      domainproduct.Products
		readErr   error
		holderErr error
	)

	// 保持役: 商品行を排他ロックし、読み取り役の完了を確認するまで保持し続ける。
	go func() {
		defer close(holderEnd)
		signalLockHeld := sync.OnceFunc(func() { close(lockHeld) })
		defer signalLockHeld()
		holderErr = newTxManager().Do(ctx, func(txCtx context.Context) error {
			if _, lockErr := repo.LockByID(txCtx, targetUUID); lockErr != nil {
				return lockErr
			}
			signalLockHeld()
			<-release
			return errRollbackHolderTx
		})
	}()

	<-lockHeld

	// 読み取り役の表明はテスト本体で行う。goroutine 内の require はテストを正しく停止できない。
	go func() {
		defer close(readDone)
		read, readErr = repo.FindByIDs(ctx, []uuid.UUID{targetUUID})
	}()

	select {
	case <-readDone:
	case <-time.After(readCompletionGracePeriod):
		t.Error("FindByIDs が行ロックの解放を待たされた")
	}

	close(release)
	<-holderEnd
	<-readDone
	require.ErrorIs(t, holderErr, errRollbackHolderTx)
	require.NoError(t, readErr)
	assert.Len(t, read, 1)
}

// Test_lockByIDsSerializesConcurrentUpdates は、LockByIDs が同一商品への並行取得を直列化することを
// 実 DB の 2 トランザクションで検証します。FindByIDs との違いはロックを取るかどうかだけであり、
// 共通の契約テスト（assertBatchProductFetchContract）ではその差を表現できません。
//
// tx を 2 本同時に生かす必要があるため testkit.WithinTx（tx 1 本 + ロールバック）では表現できません。
func Test_lockByIDsSerializesConcurrentUpdates(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	newTxManager := func() tx.Manager {
		return driver.NewTransactionManager(
			testDB,
			config.NewDatabaseConfig(config.MockConfigForTest(t)),
			logging.NewTestLogger(t),
			system.NewSleeper(),
		)
	}

	ctx := context.Background()
	targetID := "cccccccc-0000-4000-8004-000000000001"
	targetUUID := mustParse(t, targetID)
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	insertProduct(ctx, t, driver.New(ctx, testDB), targetID,
		probeKeyword+"-LOCKS-RACE", nil, 1999, statusInStock, categoryElectronics, &published)
	t.Cleanup(func() {
		_, cleanupErr := driver.New(ctx, testDB).Exec(ctx, "DELETE FROM products WHERE id = $1", targetID)
		require.NoError(t, cleanupErr)
	})

	var (
		lockHeld   = make(chan struct{})
		secondDone = make(chan struct{})
		holderEnd  = make(chan struct{})

		secondAcquiredAt time.Time
		holderReleasedAt time.Time
		secondErr        error
		holderErr        error
	)

	// 後続役: 先行役が商品行を押さえている間にロックを取りに行き、解放まで待たされる。
	go func() {
		defer close(secondDone)
		<-lockHeld
		secondErr = newTxManager().Do(ctx, func(txCtx context.Context) error {
			if _, lockErr := repo.LockByIDs(txCtx, []uuid.UUID{targetUUID}); lockErr != nil {
				return lockErr
			}
			secondAcquiredAt = time.Now()

			return errRollbackHolderTx
		})
	}()

	// 先行役: 商品行を排他ロックし、後続役が待たされていることを確認してから解放する。
	go func() {
		defer close(holderEnd)
		signalLockHeld := sync.OnceFunc(func() { close(lockHeld) })
		defer signalLockHeld()
		holderErr = newTxManager().Do(ctx, func(txCtx context.Context) error {
			if _, lockErr := repo.LockByIDs(txCtx, []uuid.UUID{targetUUID}); lockErr != nil {
				return lockErr
			}
			signalLockHeld()

			select {
			case <-secondDone:
				t.Error("後続役が先行役のロックを待たずに完了した")
			case <-time.After(raceBlockedGracePeriod):
			}
			holderReleasedAt = time.Now()

			return errRollbackHolderTx
		})
	}()

	<-holderEnd
	<-secondDone
	require.ErrorIs(t, holderErr, errRollbackHolderTx)
	require.ErrorIs(t, secondErr, errRollbackHolderTx)
	// 後続役が完了したのがロック待ちの結果であることを、取得時刻の前後で裏づける。
	assert.True(t, secondAcquiredAt.After(holderReleasedAt))
}

// 廃番の更新と商品行の取得を別々の tx で重ねるため、tx を 1 本だけ開く testkit.WithinTx は使えません。
func Test_lockByIDsReturnsDiscontinuationCommittedWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	newTxManager := func() tx.Manager {
		return driver.NewTransactionManager(
			testDB,
			config.NewDatabaseConfig(config.MockConfigForTest(t)),
			logging.NewTestLogger(t),
			system.NewSleeper(),
		)
	}

	ctx := context.Background()
	targetID := "cccccccc-0000-4000-8005-000000000001"
	targetUUID := mustParse(t, targetID)
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	discontinuedAt := published.Add(time.Hour)

	insertProduct(ctx, t, driver.New(ctx, testDB), targetID,
		probeKeyword+"-DISCONTINUE-RACE", nil, 1999, statusInStock, categoryElectronics, &published)
	t.Cleanup(func() {
		_, cleanupErr := driver.New(ctx, testDB).Exec(ctx, "DELETE FROM products WHERE id = $1", targetID)
		require.NoError(t, cleanupErr)
	})

	var (
		lockHeld  = make(chan struct{})
		waiterPID = make(chan int, 1)
		waiterEnd = make(chan struct{})
		holderEnd = make(chan struct{})

		locked    domainproduct.Products
		waiterErr error
		holderErr error
	)

	// 後続役: 先行役の通知を受けて商品行の取得に進む。
	go func() {
		defer close(waiterEnd)
		<-lockHeld
		waiterErr = newTxManager().Do(ctx, func(txCtx context.Context) error {
			var pid int
			if scanErr := driver.New(txCtx, testDB).QueryRow(txCtx, "SELECT pg_backend_pid()").Scan(&pid); scanErr != nil {
				return scanErr
			}
			waiterPID <- pid

			var lockErr error
			locked, lockErr = repo.LockByIDs(txCtx, []uuid.UUID{targetUUID})

			return lockErr
		})
	}()

	// 先行役: 後続役が自分のロックを待っていることを確かめてから、廃番を確定する。
	go func() {
		defer close(holderEnd)
		signalLockHeld := sync.OnceFunc(func() { close(lockHeld) })
		defer signalLockHeld()
		holderErr = newTxManager().Do(ctx, func(txCtx context.Context) error {
			entity, lockErr := repo.LockByID(txCtx, targetUUID)
			if lockErr != nil {
				return lockErr
			}
			if discontinueErr := entity.Discontinue(discontinuedAt); discontinueErr != nil {
				return discontinueErr
			}
			if _, updateErr := repo.Update(txCtx, entity); updateErr != nil {
				return updateErr
			}
			signalLockHeld()

			select {
			case pid := <-waiterPID:
				return waitUntilBlockedByCurrentTx(txCtx, driver.New(txCtx, testDB), pid)
			case <-waiterEnd:
				return errWaiterNotBlocked
			}
		})
	}()

	<-holderEnd
	<-waiterEnd
	require.NoError(t, holderErr)
	require.NoError(t, waiterErr)
	require.Len(t, locked, 1)
	require.NotNil(t, locked[0].DiscontinuedAt())
	assert.True(t, discontinuedAt.Equal(*locked[0].DiscontinuedAt()))
}

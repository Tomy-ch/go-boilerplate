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

	// raceTestTimeout は、検証用商品の作成から 2 本の処理の完了までの上限です。後始末には別に同じ長さを与えます。
	raceTestTimeout = time.Minute

	// lockWaitDeadline は、先行役が、後続役のロック待ちを確かめるまでに待つ上限です。
	lockWaitDeadline = 10 * time.Second

	// lockWaitPollInterval は、ロック待ちを確かめる間隔です。
	lockWaitPollInterval = 10 * time.Millisecond
)

// errWaiterNotBlocked は、後続役が先行役のロックを待たなかったことを表す番兵です。
var errWaiterNotBlocked = xerrors.New("waiter was not blocked by holder tx")

// errRollbackHolderTx は、ロック保持役の tx をロールバックさせるための番兵です。
var errRollbackHolderTx = xerrors.New("rollback holder tx")

// sendBackendPID は、db の接続の PID を pid へ送ります。
func sendBackendPID(ctx context.Context, db driver.DBTX, pid chan<- int) error {
	var v int
	if err := db.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&v); err != nil {
		return err
	}

	select {
	case pid <- v:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// waitUntilBlocked は、waiterPID で受け取った接続が、db のトランザクションのロックを待つまで待機します。
// 待たずに終わった場合と、期限までに待ち始めなかった場合はエラーを返します。
func waitUntilBlocked(ctx context.Context, db driver.DBTX, waiterPID <-chan int, waiterEnd <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, lockWaitDeadline)
	defer cancel()

	var pid int
	select {
	case pid = <-waiterPID:
	case <-waiterEnd:
		return errWaiterNotBlocked
	case <-ctx.Done():
		return ctx.Err()
	}

	for {
		var blocked bool
		if err := db.QueryRow(ctx, "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return nil
		}

		select {
		case pid = <-waiterPID:
		case <-waiterEnd:
			return errWaiterNotBlocked
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockWaitPollInterval):
		}
	}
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

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	defer cancel()
	targetID := "cccccccc-0000-4000-8003-000000000001"
	targetUUID := mustParse(t, targetID)
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		_, cleanupErr := driver.New(cleanupCtx, testDB).Exec(cleanupCtx, "DELETE FROM products WHERE id = $1", targetID)
		require.NoError(t, cleanupErr)
	})
	insertProduct(ctx, t, driver.New(ctx, testDB), targetID,
		probeKeyword+"-FINDS-RACE", nil, 1999, statusInStock, categoryElectronics, &published)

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

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	defer cancel()
	targetID := "cccccccc-0000-4000-8004-000000000001"
	targetUUID := mustParse(t, targetID)
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		_, cleanupErr := driver.New(cleanupCtx, testDB).Exec(cleanupCtx, "DELETE FROM products WHERE id = $1", targetID)
		require.NoError(t, cleanupErr)
	})
	insertProduct(ctx, t, driver.New(ctx, testDB), targetID,
		probeKeyword+"-LOCKS-RACE", nil, 1999, statusInStock, categoryElectronics, &published)

	var (
		lockHeld   = make(chan struct{})
		secondPID  = make(chan int, 1)
		secondDone = make(chan struct{})
		holderEnd  = make(chan struct{})

		secondErr error
		holderErr error
	)

	// 後続役: 先行役が商品行を押さえている間にロックを取りに行き、解放まで待たされる。
	go func() {
		defer close(secondDone)
		<-lockHeld
		secondErr = newTxManager().Do(ctx, func(txCtx context.Context) error {
			if pidErr := sendBackendPID(txCtx, driver.New(txCtx, testDB), secondPID); pidErr != nil {
				return pidErr
			}
			if _, lockErr := repo.LockByIDs(txCtx, []uuid.UUID{targetUUID}); lockErr != nil {
				return lockErr
			}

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

			if waitErr := waitUntilBlocked(txCtx, driver.New(txCtx, testDB), secondPID, secondDone); waitErr != nil {
				return waitErr
			}

			return errRollbackHolderTx
		})
	}()

	<-holderEnd
	<-secondDone
	require.ErrorIs(t, holderErr, errRollbackHolderTx)
	require.ErrorIs(t, secondErr, errRollbackHolderTx)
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

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	defer cancel()
	targetID := "cccccccc-0000-4000-8005-000000000001"
	targetUUID := mustParse(t, targetID)
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	discontinuedAt := published.Add(time.Hour)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		_, cleanupErr := driver.New(cleanupCtx, testDB).Exec(cleanupCtx, "DELETE FROM products WHERE id = $1", targetID)
		require.NoError(t, cleanupErr)
	})
	insertProduct(ctx, t, driver.New(ctx, testDB), targetID,
		probeKeyword+"-DISCONTINUE-RACE", nil, 1999, statusInStock, categoryElectronics, &published)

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
			if pidErr := sendBackendPID(txCtx, driver.New(txCtx, testDB), waiterPID); pidErr != nil {
				return pidErr
			}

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

			return waitUntilBlocked(txCtx, driver.New(txCtx, testDB), waiterPID, waiterEnd)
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

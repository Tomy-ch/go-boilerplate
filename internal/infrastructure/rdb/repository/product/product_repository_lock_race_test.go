package product

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	domainproduct "go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readCompletionGracePeriod は、ロックを待たされていないことを確認するために読み取りへ与える時間です。
// 高負荷でこの時間内に完了しない場合は「待たされた」側へ倒れるため、偽陰性の方向にだけ振れます。
const (
	readCompletionGracePeriod = 3 * time.Second

	// raceTestTimeout は、検証用商品の作成から 2 本の処理の完了までの上限です。後始末には別に同じ長さを与えます。
	raceTestTimeout = time.Minute
)

// errRollbackHolderTx は、試験の tx をロールバックさせるための番兵です。
var errRollbackHolderTx = xerrors.New("rollback holder tx")

type productRows struct {
	product model.Product
	images  []model.ProductImage
}

// 保持役の tx が行ロックを持つ間に、別の接続で読みます。両方から見えるよう商品を先に確定するので、
// testkit.WithinTx（tx 1 本 + ロールバック）では表現できず、後始末で物理削除します。
func Test_findByIDsDoesNotWaitForRowLocks(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	txManager := driver.NewTransactionManager(
		testDB,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)

	targetUUID := mustParse(t, "cccccccc-0000-4000-8003-000000000001")
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.Product.WithContext(driver.WithQueryName(cleanupCtx, "product.test_delete_race_product")).
			Where(q.Product.ID.Eq(targetUUID)).Delete()
		require.NoError(t, cleanupErr)
	})

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
		ID: targetUUID, Name: probeKeyword + "-FINDS-RACE", Price: decimal.FromInt(1999), Quantity: 10, PublishedAt: &published,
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
		holderErr = txManager.Do(ctx, func(txCtx context.Context) error {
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

// tx を 2 本同時に生かす必要があるため testkit.WithinTx（tx 1 本 + ロールバック）では表現できません。
func Test_lockByIDsSerializesConcurrentUpdates(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	txManager := driver.NewTransactionManager(
		testDB,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)

	targetUUID := mustParse(t, "cccccccc-0000-4000-8004-000000000001")
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.Product.WithContext(driver.WithQueryName(cleanupCtx, "product.test_delete_race_product")).
			Where(q.Product.ID.Eq(targetUUID)).Delete()
		require.NoError(t, cleanupErr)
	})

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
		ID: targetUUID, Name: probeKeyword + "-LOCKS-RACE", Price: decimal.FromInt(1999), Quantity: 10, PublishedAt: &published,
	})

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
		secondErr = txManager.Do(ctx, func(txCtx context.Context) error {
			if pidErr := testkit.SendBackendPID(txCtx, testDB, secondPID); pidErr != nil {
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
		holderErr = txManager.Do(ctx, func(txCtx context.Context) error {
			if _, lockErr := repo.LockByIDs(txCtx, []uuid.UUID{targetUUID}); lockErr != nil {
				return lockErr
			}
			signalLockHeld()

			if waitErr := testkit.WaitUntilBlocked(txCtx, testDB, secondPID, secondDone); waitErr != nil {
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

// tx を 2 本同時に生かす必要があるため testkit.WithinTx（tx 1 本 + ロールバック）では表現できません。
func Test_lockByIDsLeavesOtherProductsUnlocked(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	txManager := driver.NewTransactionManager(
		testDB,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)

	lockedID := mustParse(t, "cccccccc-0000-4000-8007-000000000001")
	otherID := mustParse(t, "cccccccc-0000-4000-8007-000000000002")
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.Product.WithContext(driver.WithQueryName(cleanupCtx, "product.test_delete_race_product")).
			Where(q.Product.ID.In(lockedID, otherID)).Delete()
		require.NoError(t, cleanupErr)
	})

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	for _, id := range []uuid.UUID{lockedID, otherID} {
		productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
			ID: id, Name: probeKeyword + "-LOCKS-OTHER", Price: decimal.FromInt(1999), Quantity: 10, PublishedAt: &published,
		})
	}

	var others domainproduct.Products
	require.NoError(t, txManager.Do(ctx, func(txCtx context.Context) error {
		if _, lockErr := repo.LockByIDs(txCtx, []uuid.UUID{lockedID}); lockErr != nil {
			return lockErr
		}

		// txCtx ではなく ctx を渡し、別の tx でロックを取る。
		return txManager.Do(ctx, func(otherCtx context.Context) error {
			var lockErr error
			others, lockErr = repo.LockByIDs(otherCtx, []uuid.UUID{otherID})

			return lockErr
		})
	}))
	require.Len(t, others, 1)
	assert.Equal(t, otherID, others[0].ID())
}

// 廃番の更新と商品行の取得を別々の tx で重ねるため、tx を 1 本だけ開く testkit.WithinTx は使えません。
func Test_lockByIDsReturnsDiscontinuationCommittedWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用商品の作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	txManager := driver.NewTransactionManager(
		testDB,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)

	targetUUID := mustParse(t, "cccccccc-0000-4000-8005-000000000001")
	published := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	discontinuedAt := published.Add(time.Hour)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cleanupCancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.Product.WithContext(driver.WithQueryName(cleanupCtx, "product.test_delete_race_product")).
			Where(q.Product.ID.Eq(targetUUID)).Delete()
		require.NoError(t, cleanupErr)
	})

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
		ID: targetUUID, Name: probeKeyword + "-DISCONTINUE-RACE", Price: decimal.FromInt(1999), Quantity: 10, PublishedAt: &published,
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
		waiterErr = txManager.Do(ctx, func(txCtx context.Context) error {
			if pidErr := testkit.SendBackendPID(txCtx, testDB, waiterPID); pidErr != nil {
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
		holderErr = txManager.Do(ctx, func(txCtx context.Context) error {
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

			return testkit.WaitUntilBlocked(txCtx, testDB, waiterPID, waiterEnd)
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

func newRaceTxManager(t *testing.T, db driver.DatabaseDriver) tx.Manager {
	t.Helper()

	return driver.NewTransactionManager(
		db,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)
}

func deleteRaceProductsAfterTest(t *testing.T, db driver.DatabaseDriver, ids ...uuid.UUID) {
	t.Helper()

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cancel()
		q := query.Use(driver.Gorm(ctx, db))
		_, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_delete_race_product")).
			Where(q.Product.ID.In(ids...)).Delete()
		require.NoError(t, err)
	})
}

// lockWhileMasterChanges は、商品の状態とカテゴリを替えたトランザクションの確定を、別のトランザクションの lock に待たせ、
// lock の結果を返します。替えた後の版は 2 です。
func lockWhileMasterChanges(
	t *testing.T, db driver.DatabaseDriver, id uuid.UUID, statusID, categoryID string,
	lock func(ctx context.Context) (domainproduct.Products, error),
) (domainproduct.Products, error) {
	t.Helper()

	testkit.HoldSuiteSerialization(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	defer cancel()
	txManager := newRaceTxManager(t, db)
	deleteRaceProductsAfterTest(t, db, id)
	productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: id, Name: probeKeyword + "-MASTER-RACE", Price: decimal.FromInt(1999), Quantity: 10,
		StatusID: mustParse(t, statusInStock), CategoryID: mustParse(t, categoryElectronics),
	})
	newStatusID, newCategoryID := mustParse(t, statusID), mustParse(t, categoryID)

	var (
		changed   = make(chan struct{})
		waiterPID = make(chan int, 1)
		waiterEnd = make(chan struct{})

		locked    domainproduct.Products
		waiterErr error
	)
	signalChanged := sync.OnceFunc(func() { close(changed) })
	go func() {
		defer close(waiterEnd)
		<-changed
		waiterErr = txManager.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, db, waiterPID); err != nil {
				return err
			}
			var err error
			locked, err = lock(txCtx)

			return err
		})
	}()
	holderErr := txManager.Do(ctx, func(txCtx context.Context) error {
		q := query.Use(driver.Gorm(txCtx, db))
		if _, err := q.Product.WithContext(driver.WithQueryName(txCtx, "product.test_change_race_master")).
			Where(q.Product.ID.Eq(id)).
			UpdateSimple(
				q.Product.StatusID.Value(newStatusID), q.Product.CategoryID.Value(newCategoryID), q.Product.LockVersion.Add(1),
			); err != nil {
			return err
		}
		signalChanged()

		return testkit.WaitUntilBlocked(txCtx, db, waiterPID, waiterEnd)
	})
	signalChanged()
	<-waiterEnd
	require.NoError(t, holderErr)

	return locked, waiterErr
}

func requireLockedMaster(t *testing.T, locked domainproduct.Products, id uuid.UUID, statusID, status, categoryID, category string) {
	t.Helper()

	require.Len(t, locked, 1)
	assert.Equal(t, id, locked[0].ID())
	assert.Equal(t, 2, locked[0].Version())
	assert.Equal(t, mustParse(t, statusID), locked[0].Status().ID())
	assert.Equal(t, status, locked[0].Status().Name())
	assert.Equal(t, mustParse(t, categoryID), locked[0].Category().ID())
	assert.Equal(t, category, locked[0].Category().Name())
}

func Test_lockByIDReturnsMasterCommittedWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	lockByID := func(id uuid.UUID) func(context.Context) (domainproduct.Products, error) {
		return func(ctx context.Context) (domainproduct.Products, error) {
			entity, err := repo.LockByID(ctx, id)
			if err != nil {
				return nil, err
			}

			return domainproduct.Products{entity}, nil
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待つ間に状態が変わると、変わった後の商品を返す", func(t *testing.T) {
			t.Parallel()

			id := mustParse(t, "cccccccc-0000-4000-8008-000000000001")
			locked, err := lockWhileMasterChanges(t, testDB, id, statusOutOfStock, categoryElectronics, lockByID(id))
			require.NoError(t, err)
			requireLockedMaster(t, locked, id, statusOutOfStock, "在庫切れ", categoryElectronics, "電子機器")
		})

		t.Run("待つ間にカテゴリが変わると、変わった後の商品を返す", func(t *testing.T) {
			t.Parallel()

			id := mustParse(t, "cccccccc-0000-4000-8008-000000000002")
			locked, err := lockWhileMasterChanges(t, testDB, id, statusInStock, categoryBooks, lockByID(id))
			require.NoError(t, err)
			requireLockedMaster(t, locked, id, statusInStock, "在庫あり", categoryBooks, "書籍")
		})
	})
}

func Test_lockByIDsReturnsMasterCommittedWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	lockByIDs := func(id uuid.UUID) func(context.Context) (domainproduct.Products, error) {
		return func(ctx context.Context) (domainproduct.Products, error) {
			return repo.LockByIDs(ctx, []uuid.UUID{id})
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待つ間に状態が変わると、変わった後の商品を返す", func(t *testing.T) {
			t.Parallel()

			id := mustParse(t, "cccccccc-0000-4000-8009-000000000001")
			locked, err := lockWhileMasterChanges(t, testDB, id, statusOutOfStock, categoryElectronics, lockByIDs(id))
			require.NoError(t, err)
			requireLockedMaster(t, locked, id, statusOutOfStock, "在庫切れ", categoryElectronics, "電子機器")
		})

		t.Run("待つ間にカテゴリが変わると、変わった後の商品を返す", func(t *testing.T) {
			t.Parallel()

			id := mustParse(t, "cccccccc-0000-4000-8009-000000000002")
			locked, err := lockWhileMasterChanges(t, testDB, id, statusInStock, categoryBooks, lockByIDs(id))
			require.NoError(t, err)
			requireLockedMaster(t, locked, id, statusInStock, "在庫あり", categoryBooks, "書籍")
		})
	})
}

func Test_lockByIDsLocksSmallerIDFirst(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, testDB)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txManager := newRaceTxManager(t, testDB)
	lowID := mustParse(t, "cccccccc-0000-4000-800a-000000000001")
	highID := mustParse(t, "cccccccc-0000-4000-800a-000000000002")
	deleteRaceProductsAfterTest(t, testDB, lowID, highID)

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	// 大きい ID を先に入れ、表に並ぶ順のままロックしても通らないようにする。
	for _, id := range []uuid.UUID{highID, lowID} {
		productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
			ID: id, Name: probeKeyword + "-LOCKS-ORDER", Price: decimal.FromInt(1999), Quantity: 10,
		})
	}

	var (
		highHeld  = make(chan struct{})
		waiterPID = make(chan int, 1)
		waiterEnd = make(chan struct{})

		waiterErr, lowErr error
	)
	signalHighHeld := sync.OnceFunc(func() { close(highHeld) })
	go func() {
		defer close(waiterEnd)
		<-highHeld
		waiterErr = txManager.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, testDB, waiterPID); err != nil {
				return err
			}
			_, err := repo.LockByIDs(txCtx, []uuid.UUID{highID, lowID})

			return err
		})
	}()
	holderErr := txManager.Do(ctx, func(txCtx context.Context) error {
		if _, err := repo.LockByID(txCtx, highID); err != nil {
			return err
		}
		signalHighHeld()
		if err := testkit.WaitUntilBlocked(txCtx, testDB, waiterPID, waiterEnd); err != nil {
			return err
		}
		lowErr = testkit.TryKeyShareLock(ctx, testDB, "products", lowID)

		return nil
	})
	signalHighHeld()
	<-waiterEnd

	require.NoError(t, holderErr)
	require.NoError(t, waiterErr)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, lowErr, &pgErr)
	assert.Equal(t, "55P03", pgErr.Code)
}

func Test_lockByIDsExcludesProductCreatedWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, testDB)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txManager := newRaceTxManager(t, testDB)
	existingID := mustParse(t, "cccccccc-0000-4000-800b-000000000001")
	createdID := mustParse(t, "cccccccc-0000-4000-800b-000000000002")
	deleteRaceProductsAfterTest(t, testDB, existingID, createdID)

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
		ID: existingID, Name: probeKeyword + "-LOCKS-EXISTING", Price: decimal.FromInt(1999), Quantity: 10,
	})

	var (
		existingHeld = make(chan struct{})
		waiterPID    = make(chan int, 1)
		waiterEnd    = make(chan struct{})

		locked    domainproduct.Products
		waiterErr error
	)
	signalExistingHeld := sync.OnceFunc(func() { close(existingHeld) })
	go func() {
		defer close(waiterEnd)
		<-existingHeld
		waiterErr = txManager.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, testDB, waiterPID); err != nil {
				return err
			}
			var err error
			locked, err = repo.LockByIDs(txCtx, []uuid.UUID{existingID, createdID})

			return err
		})
	}()
	// 途中で止まっても、待つ側が終わってから商品の削除に進む。
	t.Cleanup(func() {
		signalExistingHeld()
		cancel()
		<-waiterEnd
	})
	holderErr := txManager.Do(ctx, func(txCtx context.Context) error {
		if _, err := repo.LockByID(txCtx, existingID); err != nil {
			return err
		}
		signalExistingHeld()
		if err := testkit.WaitUntilBlocked(txCtx, testDB, waiterPID, waiterEnd); err != nil {
			return err
		}
		productfixture.InsertProduct(txCtx, t, testDB, productfixture.Product{
			ID: createdID, Name: probeKeyword + "-LOCKS-CREATED", Price: decimal.FromInt(1999), Quantity: 10,
		})

		return nil
	})
	signalExistingHeld()
	<-waiterEnd

	require.NoError(t, holderErr)
	require.NoError(t, waiterErr)
	require.Len(t, locked, 1)
	assert.Equal(t, existingID, locked[0].ID())
}

func findProductRows(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) (productRows, error) {
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.test_take_race_product")).
		Where(q.Product.ID.Eq(id)).
		Take()
	if err != nil {
		return productRows{}, err
	}
	images, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_find_race_images")).
		Where(q.ProductImage.ProductID.Eq(id)).
		Order(q.ProductImage.ID).
		Find()
	if err != nil {
		return productRows{}, err
	}

	rows := productRows{product: *row}
	for _, image := range images {
		rows.images = append(rows.images, *image)
	}

	return rows, nil
}

func Test_updateRejectsVersionCommittedWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ版の商品の更新が先の更新の確定を待つと、ErrVersionConflictになり先の行と画像が残る", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := mustParse(t, "cccccccc-0000-4000-8006-000000000001")
			t.Cleanup(func() {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), raceTestTimeout)
				defer cleanupCancel()
				q := query.Use(driver.Gorm(cleanupCtx, testDB))
				_, err := q.ProductImage.WithContext(driver.WithQueryName(cleanupCtx, "product.test_delete_race_images")).
					Where(q.ProductImage.ProductID.Eq(id)).Delete()
				require.NoError(t, err)
				_, err = q.Product.WithContext(driver.WithQueryName(cleanupCtx, "product.test_delete_race_product")).
					Where(q.Product.ID.Eq(id)).Delete()
				require.NoError(t, err)
			})
			productfixture.InsertProduct(ctx, t, testDB, productfixture.Product{
				ID: id, Name: probeKeyword + "-UPDATE-RACE", Price: decimal.FromInt(1999), Quantity: 10,
			})
			edit := func(name string, image domainproduct.Image) *domainproduct.Product {
				attrs := distinctAttributes(t)
				attrs.Name, attrs.Images = name, []domainproduct.Image{image}
				entity, err := domainproduct.Reconstruct(id, attrs, 1, testCreatedAt)
				require.NoError(t, err)

				return entity
			}
			firstImage := newImage(t, "update_race_first", "products/first.png", 1)
			first := edit("先の更新", firstImage)
			second := edit("後の更新", newImage(t, "update_race_second", "products/second.png", 2))
			txManager := driver.NewTransactionManager(
				testDB,
				config.NewDatabaseConfig(config.MockConfigForTest(t, func(l *config.Loader) { l.Database.TxMaxRetries = 1 })),
				logging.NewTestLogger(t),
				system.NewSleeper(),
			)

			var (
				updated   = make(chan struct{})
				secondPID = make(chan int, 1)
				secondEnd = make(chan struct{})

				updateErr, secondErr    error
				afterFirst, afterSecond productRows
			)
			signalUpdated := sync.OnceFunc(func() { close(updated) })
			go func() {
				defer close(secondEnd)
				<-updated
				secondErr = txManager.Do(ctx, func(txCtx context.Context) error {
					if err := testkit.SendBackendPID(txCtx, testDB, secondPID); err != nil {
						return err
					}
					_, updateErr = repo.Update(txCtx, second)
					// 書いてからエラーを返しても見つけられるよう、同じ tx の中で読む。
					var err error
					if afterSecond, err = findProductRows(txCtx, testDB, id); err != nil {
						return err
					}
					return errRollbackHolderTx
				})
			}()
			firstErr := txManager.Do(ctx, func(txCtx context.Context) error {
				if _, err := repo.Update(txCtx, first); err != nil {
					return err
				}
				var err error
				if afterFirst, err = findProductRows(txCtx, testDB, id); err != nil {
					return err
				}
				signalUpdated()
				return testkit.WaitUntilBlocked(txCtx, testDB, secondPID, secondEnd)
			})
			signalUpdated()
			<-secondEnd

			require.NoError(t, firstErr)
			require.ErrorIs(t, updateErr, domainproduct.ErrVersionConflict)
			require.ErrorIs(t, secondErr, errRollbackHolderTx)
			assert.Equal(t, "先の更新", afterFirst.product.Name)
			require.Len(t, afterFirst.images, 1)
			assert.Equal(t, firstImage.ID(), afterFirst.images[0].ID)
			assert.Equal(t, firstImage.ImagePath(), afterFirst.images[0].ImagePath)
			assert.EqualValues(t, firstImage.DisplaySort(), afterFirst.images[0].DisplaySort)
			assert.Equal(t, afterFirst, afterSecond)
		})
	})
}

package cart

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	domaincart "go-boilerplate/internal/domain/cart"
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
	"gorm.io/gorm/clause"
)

// lockNotAvailable は、NOWAIT で行のロックを取れなかったときの PostgreSQL のエラーコードです。
const lockNotAvailable = "55P03"

// heldCartDeadline は、2 つの tx の両方に掛ける期限です。片方が失敗しても、もう片方を待ち続けないようにします。
const heldCartDeadline = 30 * time.Second

// errRollbackRaceTx は、ロックを取れた後続役の tx をロールバックさせるための番兵です。
var errRollbackRaceTx = xerrors.New("rollback race tx")

// deleteExpiredRace は、期限の延長と競合させた DeleteExpired の結果です。
type deleteExpiredRace struct {
	extended       *domaincart.Cart
	deleted        int
	remaining      domaincart.Carts
	remainingItems int64
}

func newTxManager(t *testing.T, db driver.DatabaseDriver) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		db,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)
}

// createCommittedCart は、カートを確定させ、試験の終わりに消します。
// 並列のサブテストで testkit.HoldSuiteSerialization を使うときは、親でなくサブテストの t を渡します。
// 親が占有したまま子を待つと、同じ占有を待つほかの試験が実行枠を埋めたときに、子が始まらず固まるためです。
func createCommittedCart(t *testing.T, repo *repository, c *domaincart.Cart) {
	t.Helper()
	deleteCartAtEnd(t, repo.db, c.ID())
	require.NoError(t, newTxManager(t, repo.db).Do(context.Background(), func(ctx context.Context) error { return repo.Create(ctx, c) }))
}

// deleteCartAtEnd は、確定したカートが残っていれば、試験の終わりに消します。
func deleteCartAtEnd(t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, db))
		_, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.delete_cart")).Where(q.Cart.ID.Eq(id)).Delete()
		require.NoError(t, err)
	})
}

// insertCommittedProduct は、商品を確定させ、試験の終わりに消します。明細を持つカートより先に呼びます。
func insertCommittedProduct(t *testing.T, db driver.DatabaseDriver, seed string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := mustParse(t, seed)
	t.Cleanup(func() {
		q := query.Use(driver.Gorm(ctx, db))
		_, err := q.Product.WithContext(driver.WithQueryName(ctx, "cart_test.delete_product")).Where(q.Product.ID.Eq(id)).Delete()
		require.NoError(t, err)
	})
	return productfixture.InsertProduct(ctx, t, db, productfixture.Product{ID: id, Price: decimal.FromInt(1000), Quantity: 20})
}

// ほかの tx のロックを確かめるときは、その tx の外の ctx を渡します。tx の中の ctx では、自分のロックと競合しません。
func tryLockCart(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.lock_cart")).
		Select(q.Cart.ID).
		Where(q.Cart.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Take()
	return err
}

func requireLockNotAvailable(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, lockNotAvailable, pgErr.Code)
}

// Test_lockSerializesConcurrentCartUpdates は、LockByID が同一カートへの並行更新を直列化することを
// 実 DB の 2 トランザクションで検証します。
//
// tx を 2 本同時に生かす必要があるため testkit.WithinTx（tx 1 本 + ロールバック）では表現できません。
// 先行役をコミットさせる必要から、検証用カートは後始末で物理削除します。
func Test_lockSerializesConcurrentCartUpdates(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 検証用カートの作成から 2 本の tx の完了までを、他パッケージの CASCADE TRUNCATE から守る。
	testkit.HoldSuiteSerialization(t, testDB)

	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	txm := newSingleAttemptTxManager(t, testDB)
	target := newGuestCart(t, "rce")
	createCommittedCart(t, repo, target)
	ctx, cancel := context.WithTimeout(t.Context(), heldCartDeadline)

	firstLocked, secondPID, secondDone := make(chan struct{}), make(chan int, 1), make(chan struct{})
	var secondErr error
	var secondResult *domaincart.Cart

	// 後続役: 先行役がカート行を押さえている間にロックを取りに行き、確定まで待たされる。
	go func() {
		defer close(secondDone)
		select {
		case <-firstLocked:
		case <-ctx.Done():
			secondErr = ctx.Err()
			return
		}
		secondErr = txm.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, testDB, secondPID); err != nil {
				return err
			}
			locked, err := repo.LockByID(txCtx, target.ID())
			if err != nil {
				return err
			}
			secondResult = locked
			return errRollbackRaceTx
		})
	}()
	// 途中で失敗しても、後続役の tx が終わってからカートを消す。
	t.Cleanup(func() {
		cancel()
		<-secondDone
	})

	extended := baseTime.Add(72 * time.Hour)

	// 先行役: カート行を排他ロックし、後続役が待ち始めてから有効期限の延長を確定させる。
	firstErr := txm.Do(ctx, func(txCtx context.Context) error {
		locked, err := repo.LockByID(txCtx, target.ID())
		if err != nil {
			return err
		}
		close(firstLocked)
		if err = testkit.WaitUntilBlocked(txCtx, testDB, secondPID, secondDone); err != nil {
			return err
		}
		locked.Touch(extended, 0)
		return repo.Update(txCtx, locked)
	})
	if firstErr != nil {
		cancel()
	}
	<-secondDone
	require.NoError(t, firstErr, "後続役のエラー: %v", secondErr)

	require.ErrorIs(t, secondErr, errRollbackRaceTx)
	// 先行役が確定した以上、待たされていた後続役が読み出すのは延長後のカートになる。
	require.Equal(t, extended.UTC(), secondResult.ExpiresAt().UTC())
}

// newSingleAttemptTxManager は、失敗した tx をやり直さない tx の管理を作ります。
func newSingleAttemptTxManager(t *testing.T, db driver.DatabaseDriver) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		db,
		config.NewDatabaseConfig(config.MockConfigForTest(t, func(l *config.Loader) { l.Database.TxMaxRetries = 1 })),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)
}

func requireExistingCartHeldUntilCommit(t *testing.T) {
	t.Helper()

	db := testkit.NewIsolatedSchema(t, "carts", "cart_items").
		Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: db}
	txm := newSingleAttemptTxManager(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), heldCartDeadline)
	defer cancel()

	ownerID := mustNewUUID(t)
	existing, another := newOwnerCart(t, ownerID), newOwnerCart(t, ownerID)
	require.NoError(t, repo.Create(ctx, existing))

	extended := baseTime.Add(72 * time.Hour)
	held, waiterPID, waiterEnd := make(chan struct{}), make(chan int, 1), make(chan struct{})
	var waiterErr error
	var updated int64
	go func() {
		defer close(waiterEnd)
		select {
		case <-held:
		case <-ctx.Done():
			waiterErr = ctx.Err()
			return
		}
		waiterErr = txm.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, db, waiterPID); err != nil {
				return err
			}
			q := query.Use(driver.Gorm(txCtx, db))
			res, err := q.Cart.WithContext(driver.WithQueryName(txCtx, "cart_test.extend_cart")).
				Where(q.Cart.UserID.Eq(ownerID)).UpdateSimple(q.Cart.ExpiresAt.Value(extended))
			updated = res.RowsAffected
			return err
		})
	}()
	defer func() {
		cancel()
		<-waiterEnd
	}()

	var got *domaincart.Cart
	holderErr := txm.Do(ctx, func(txCtx context.Context) error {
		var err error
		if got, err = repo.CreateOwnerIfAbsent(txCtx, another); err != nil {
			return err
		}
		close(held)
		return testkit.WaitUntilBlocked(txCtx, db, waiterPID, waiterEnd)
	})
	require.NoError(t, holderErr)
	<-waiterEnd
	require.NoError(t, waiterErr)
	assert.Equal(t, existing.ID(), got.ID())
	assert.Equal(t, int64(1), updated)
	stored, err := repo.FindByOwnerID(ctx, ownerID)
	require.NoError(t, err)
	assert.True(t, extended.Equal(stored.ExpiresAt()))
}

// raceDeleteExpiredWithExtension は、明細を 1 つ持つ会員のカートの期限を、DeleteExpired の基準の時刻
// ちょうどまで延ばす tx が確定していない間に、DeleteExpired を始めます。延ばす tx は、DeleteExpired がその行を待ち始めてから、extendErr が nil なら
// 確定し、nil でなければロールバックします。others は、競合させずに置くカートです。
func raceDeleteExpiredWithExtension(
	t *testing.T, extendErr error, limit int32, others ...*domaincart.Cart,
) deleteExpiredRace {
	t.Helper()

	db := testkit.NewIsolatedSchema(t, "carts", "cart_items").
		Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: db}
	txm := newSingleAttemptTxManager(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), heldCartDeadline)

	target := newOwnerCart(t, mustNewUUID(t))
	require.NoError(t, target.SetItem(
		domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1}, baseTime,
	))
	require.NoError(t, repo.Create(ctx, target))
	for _, c := range others {
		require.NoError(t, repo.Create(ctx, c))
	}

	now := baseTime.Add(48 * time.Hour)
	held, waiterPID, waiterEnd := make(chan struct{}), make(chan int, 1), make(chan struct{})
	var deleted int
	var waiterErr error
	go func() {
		defer close(waiterEnd)
		select {
		case <-held:
		case <-ctx.Done():
			waiterErr = ctx.Err()
			return
		}
		waiterErr = txm.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, db, waiterPID); err != nil {
				return err
			}
			var err error
			deleted, err = repo.DeleteExpired(txCtx, now, limit)
			return err
		})
	}()
	defer func() {
		cancel()
		<-waiterEnd
	}()

	holderErr := txm.Do(ctx, func(txCtx context.Context) error {
		locked, err := repo.LockByID(txCtx, target.ID())
		if err != nil {
			return err
		}
		locked.Touch(now, 0)
		if err = repo.Update(txCtx, locked); err != nil {
			return err
		}
		close(held)
		if err = testkit.WaitUntilBlocked(txCtx, db, waiterPID, waiterEnd); err != nil {
			return err
		}
		return extendErr
	})
	require.ErrorIs(t, holderErr, extendErr)
	<-waiterEnd
	require.NoError(t, waiterErr)

	q := query.Use(driver.Gorm(ctx, db))
	rows, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.list_carts")).Find()
	require.NoError(t, err)
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	remaining, err := repo.LockByIDs(ctx, ids)
	require.NoError(t, err)
	remainingItems, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart_test.count_cart_items")).Count()
	require.NoError(t, err)

	return deleteExpiredRace{extended: target, deleted: deleted, remaining: remaining, remainingItems: remainingItems}
}

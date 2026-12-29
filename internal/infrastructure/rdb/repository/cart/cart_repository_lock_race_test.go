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
)

// raceBlockedGracePeriod は、後続役が先行役のロック解放を待たされていることを確認するために待つ時間です。
// 高負荷でこの時間内に問い合わせが届かない場合も「まだ完了していない」側に倒れるため、負荷は偽陽性を生みません。
// 待たされた事実は、後続役がロックを取れた時刻が先行役の解放より後であることでも確かめます。
// 最終状態の一致だけを見ると、ロックが外れていても後続役の往復がこの時間を超えれば同じ観測になり、
// 退行を見逃します。所要時間そのものを閾値と比べないのは、後続役の計測開始が先行役の待機開始より
// 遅れるぶん、ロックが効いていても閾値を下回るためです。
const raceBlockedGracePeriod = 300 * time.Millisecond

// lockNotAvailable は、NOWAIT で行のロックを取れなかったときの PostgreSQL のエラーコードです。
const lockNotAvailable = "55P03"

// heldCartDeadline は、2 つの tx の両方に掛ける期限です。片方が失敗しても、もう片方を待ち続けないようにします。
const heldCartDeadline = 30 * time.Second

const (
	tryUpdateLockSQL = "SELECT id FROM carts WHERE id = $1 FOR UPDATE NOWAIT"
	// tryKeyShareLockSQL は、FOR UPDATE とだけ競合します。弱いロックに変わったことを見分けるために使います。
	tryKeyShareLockSQL = "SELECT id FROM carts WHERE id = $1 FOR KEY SHARE NOWAIT"
)

// errRollbackRaceTx は、ロックを取れた後続役の tx をロールバックさせるための番兵です。
var errRollbackRaceTx = xerrors.New("rollback race tx")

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

// tryLockCart は、ctx の tx の外の接続で、lockSQL の強さの行ロックを待たずに取ります。
// driver.New を通すと ctx の tx の接続を使い、自分のロックとは競合しないため、db へ直接送ります。
func tryLockCart(ctx context.Context, db driver.DatabaseDriver, lockSQL string, id uuid.UUID) error {
	var got uuid.UUID
	return db.QueryRow(ctx, lockSQL, id).Scan(&got)
}

func assertCartLocked(ctx context.Context, t *testing.T, db driver.DatabaseDriver, lockSQL string, id uuid.UUID) {
	t.Helper()
	err := tryLockCart(ctx, db, lockSQL, id)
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

	ctx := context.Background()
	target := newGuestCart(t, "rce")
	createCommittedCart(t, repo, target)

	firstLocked := make(chan struct{})
	secondDone := make(chan struct{})
	secondErr := make(chan error, 1)
	secondResult := make(chan *domaincart.Cart, 1)
	secondAcquiredAt := make(chan time.Time, 1)
	var firstReleasedAt time.Time

	// 後続役: 先行役がカート行を押さえている間にロックを取りに行き、確定まで待たされる。
	go func() {
		defer close(secondDone)
		<-firstLocked
		secondErr <- newTxManager(t, testDB).Do(ctx, func(txCtx context.Context) error {
			locked, lockErr := repo.LockByID(txCtx, target.ID())
			if lockErr != nil {
				return lockErr
			}
			secondAcquiredAt <- time.Now()
			secondResult <- locked
			return errRollbackRaceTx
		})
	}()

	extended := baseTime.Add(72 * time.Hour)

	// 先行役: カート行を排他ロックしてから有効期限の延長を確定させる。
	require.NoError(t, newTxManager(t, testDB).Do(ctx, func(txCtx context.Context) error {
		locked, lockErr := repo.LockByID(txCtx, target.ID())
		if lockErr != nil {
			return lockErr
		}
		close(firstLocked)

		select {
		case <-secondDone:
			t.Error("後続役が先行役のロックを待たずに完了した")
		case <-time.After(raceBlockedGracePeriod):
		}
		firstReleasedAt = time.Now()

		locked.Touch(extended, 0)
		return repo.Update(txCtx, locked)
	}))

	<-secondDone
	require.ErrorIs(t, <-secondErr, errRollbackRaceTx)
	// 先行役が確定した以上、待たされていた後続役が読み出すのは延長後のカートになる。
	require.Equal(t, extended.UTC(), (<-secondResult).ExpiresAt().UTC())
	// 延長後を観測できたのがロック待ちの結果であることを、取得時刻の前後で裏づける。
	assert.True(t, (<-secondAcquiredAt).After(firstReleasedAt))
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

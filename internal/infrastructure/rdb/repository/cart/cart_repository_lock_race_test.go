package cart

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	domaincart "go-boilerplate/internal/domain/cart"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"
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

// errRollbackRaceTx は、後続役の tx を成否に関わらずロールバックさせるための番兵です。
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
func createCommittedCart(t *testing.T, repo *repository, c *domaincart.Cart) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, c))
	t.Cleanup(func() {
		_, err := driver.New(ctx, repo.db).Exec(ctx, "DELETE FROM carts WHERE id = $1", c.ID())
		require.NoError(t, err)
	})
}

// tryLockCart は、ctx の tx の外の接続で、id のカートの行ロックを待たずに取ります。
// driver.New を通すと ctx の tx の接続を使い、自分のロックとは競合しないため、db へ直接送ります。
func tryLockCart(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) error {
	var got uuid.UUID
	return db.QueryRow(ctx, "SELECT id FROM carts WHERE id = $1 FOR UPDATE NOWAIT", id).Scan(&got)
}

func assertCartLocked(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	err := tryLockCart(ctx, db, id)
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
	secondResult := make(chan *domaincart.Cart, 1)
	secondAcquiredAt := make(chan time.Time, 1)
	var firstReleasedAt time.Time

	// 後続役: 先行役がカート行を押さえている間にロックを取りに行き、確定まで待たされる。
	go func() {
		defer close(secondDone)
		<-firstLocked
		_ = newTxManager(t, testDB).Do(ctx, func(txCtx context.Context) error {
			locked, lockErr := repo.LockByID(txCtx, target.ID())
			secondAcquiredAt <- time.Now()
			if lockErr != nil {
				return xerrors.Join(errRollbackRaceTx, lockErr)
			}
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
	// 先行役が確定した以上、待たされていた後続役が読み出すのは延長後のカートになる。
	require.Equal(t, extended.UTC(), (<-secondResult).ExpiresAt().UTC())
	// 延長後を観測できたのがロック待ちの結果であることを、取得時刻の前後で裏づける。
	assert.True(t, (<-secondAcquiredAt).After(firstReleasedAt))
}

// Test_cartRowStaysLockedInTx は、行のロックを約束するメソッドが、返った後も tx の終わりまで行を押さえることを検証します。
func Test_cartRowStaysLockedInTx(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, testDB)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("LockByIDは対象の行だけを押さえる", func(t *testing.T) {
			t.Parallel()

			target, other := newGuestCart(t, "lka"), newGuestCart(t, "lkb")
			createCommittedCart(t, repo, target)
			createCommittedCart(t, repo, other)

			err := newTxManager(t, testDB).Do(context.Background(), func(ctx context.Context) error {
				_, err := repo.LockByID(ctx, target.ID())
				require.NoError(t, err)
				assertCartLocked(ctx, t, testDB, target.ID())
				require.NoError(t, tryLockCart(ctx, testDB, other.ID()))
				return nil
			})
			require.NoError(t, err)
		})

		t.Run("LockByIDsは渡した全ての行を押さえる", func(t *testing.T) {
			t.Parallel()

			first, second := newGuestCart(t, "lkc"), newGuestCart(t, "lkd")
			createCommittedCart(t, repo, first)
			createCommittedCart(t, repo, second)

			err := newTxManager(t, testDB).Do(context.Background(), func(ctx context.Context) error {
				_, err := repo.LockByIDs(ctx, []uuid.UUID{first.ID(), second.ID()})
				require.NoError(t, err)
				assertCartLocked(ctx, t, testDB, first.ID())
				assertCartLocked(ctx, t, testDB, second.ID())
				return nil
			})
			require.NoError(t, err)
		})

		t.Run("CreateOwnerIfAbsentは既にある行を押さえる", func(t *testing.T) {
			t.Parallel()

			ownerID := mustParse(t, seedUserID)
			existing := newOwnerCart(t, ownerID)
			createCommittedCart(t, repo, existing)

			err := newTxManager(t, testDB).Do(context.Background(), func(ctx context.Context) error {
				got, err := repo.CreateOwnerIfAbsent(ctx, newOwnerCart(t, ownerID))
				require.NoError(t, err)
				assert.Equal(t, existing.ID(), got.ID())
				assertCartLocked(ctx, t, testDB, existing.ID())
				return nil
			})
			require.NoError(t, err)
		})
	})
}

// Test_failedCartWriteLeavesNothing は、明細の途中で失敗した書き込みが、tx の取り消しで全て戻ることを検証します。
func Test_failedCartWriteLeavesNothing(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, testDB)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	// 1 件目の明細は書け、2 件目は存在しない商品の外部キー違反で失敗する。
	productID := insertProduct(context.Background(), t, driver.New(context.Background(), testDB), "cb000000-0000-4000-8000-000000000001")
	t.Cleanup(func() {
		_, err := driver.New(context.Background(), testDB).Exec(context.Background(), "DELETE FROM products WHERE id = $1", productID)
		require.NoError(t, err)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Createが失敗するとカートも先の明細も残らない", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			c := newGuestCart(t, "fla")
			require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
			require.NoError(
				t,
				c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1}, baseTime.Add(time.Minute)),
			)

			err := newTxManager(t, testDB).Do(ctx, func(txCtx context.Context) error { return repo.Create(txCtx, c) })

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			_, err = repo.LockByID(ctx, c.ID())
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("Updateが失敗すると期限も明細も元のまま残る", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			c := newGuestCart(t, "flb")
			require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
			createCommittedCart(t, repo, c)
			before := c.ExpiresAt()

			c.Touch(baseTime.Add(72*time.Hour), 0)
			require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 7}, baseTime))
			require.NoError(
				t,
				c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1}, baseTime.Add(time.Minute)),
			)
			err := newTxManager(t, testDB).Do(ctx, func(txCtx context.Context) error { return repo.Update(txCtx, c) })

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			got, err := repo.LockByID(ctx, c.ID())
			require.NoError(t, err)
			assert.True(t, before.Equal(got.ExpiresAt()))
			require.Len(t, got.Items(), 1)
			assert.Equal(t, 1, got.Items()[0].Quantity())
		})
	})
}

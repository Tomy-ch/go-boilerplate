package user

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

const raceTestTimeout = time.Minute

// createRaceUser は、検証用のユーザーを確定させ、テストの終わりに消します。
// 先に testkit.HoldSuiteSerialization を呼んでおきます。並列のサブテストでは、親ではなくサブテストの t を渡します。
// 親が占有したまま子を待つと、同じ占有を待つほかのテストが実行枠を埋めたときに、子が始まらず固まるためです。
func createRaceUser(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, salt, email string) uuid.UUID {
	t.Helper()

	id := uuidtestkit.NewTestFromSalt(t, salt)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), raceTestTimeout)
		defer cancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.User.WithContext(driver.WithQueryName(cleanupCtx, "user.test_delete_race_user")).
			Where(q.User.ID.Eq(id)).Delete()
		require.NoError(t, cleanupErr)
	})

	return userfixture.InsertUser(ctx, t, testDB, userfixture.User{ID: id, FirstName: "Race", Email: email})
}

func runWhileHolderHolds(
	ctx context.Context,
	t *testing.T,
	testDB driver.DatabaseDriver,
	hold, write, waiter func(txCtx context.Context) error,
) (error, error) {
	t.Helper()

	newTxManager := func() tx.Manager {
		return driver.NewTransactionManager(
			testDB,
			config.NewDatabaseConfig(config.MockConfigForTest(t)),
			logging.NewTestLogger(t),
			system.NewSleeper(),
		)
	}
	holderTx, waiterTx := newTxManager(), newTxManager()

	var (
		lockHeld  = make(chan struct{})
		waiterPID = make(chan int, 1)
		waiterEnd = make(chan struct{})
		waiterErr error
	)
	signalLockHeld := sync.OnceFunc(func() { close(lockHeld) })

	go func() {
		defer close(waiterEnd)
		<-lockHeld
		waiterErr = waiterTx.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SendBackendPID(txCtx, testDB, waiterPID); err != nil {
				return err
			}
			return waiter(txCtx)
		})
	}()

	holderErr := holderTx.Do(ctx, func(txCtx context.Context) error {
		if err := hold(txCtx); err != nil {
			return err
		}
		signalLockHeld()
		if err := testkit.WaitUntilBlocked(txCtx, testDB, waiterPID, waiterEnd); err != nil {
			return err
		}
		return write(txCtx)
	})
	signalLockHeld()
	<-waiterEnd

	return holderErr, waiterErr
}

func Test_purgeWithdrawnUsersLocksCartsInIDOrder(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	svc := &commandService{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	smallestCartID := parseUUID(t, "eeeeeeee-4444-4000-8000-0000000000f1")
	middleCartID := parseUUID(t, "eeeeeeee-4444-4000-8000-0000000000f2")
	largestCartID := parseUUID(t, "eeeeeeee-4444-4000-8000-0000000000f3")

	assertLocksInOrder := func(t *testing.T, heldCartID uuid.UUID, notYetLockedCartIDs ...uuid.UUID) {
		t.Helper()
		testkit.HoldSuiteSerialization(t, testDB)
		ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cancel()

		firstID := createRaceUser(ctx, t, testDB, "race-purge-user-1", "race.purge1@example.com")
		secondID := createRaceUser(ctx, t, testDB, "race-purge-user-2", "race.purge2@example.com")
		thirdID := createRaceUser(ctx, t, testDB, "race-purge-user-3", "race.purge3@example.com")
		ids := []uuid.UUID{firstID, secondID, thirdID}
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), raceTestTimeout)
			defer cleanupCancel()
			q := query.Use(driver.Gorm(cleanupCtx, testDB))
			_, err := q.Cart.WithContext(driver.WithQueryName(cleanupCtx, "user.test_delete_race_carts")).
				Where(q.Cart.UserID.In(ids...)).Delete()
			require.NoError(t, err)
		})
		q := query.Use(driver.Gorm(ctx, testDB))
		_, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_withdraw_race_users")).
			Where(q.User.ID.In(ids...)).
			UpdateSimple(q.User.DeletedAt.Value(time.Now()))
		require.NoError(t, err)
		// 最小の ID を真ん中に置く。SQL が並べ替えないと、どちらの端から読んでも、大きい ID が先にロックされる。
		now, err := testkit.TransactionTime(ctx, testDB)
		require.NoError(t, err)
		expiresAt := now.Add(30 * 24 * time.Hour)
		require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "user.test_insert_race_carts")).
			Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
			Create(
				&model.Cart{ID: middleCartID, UserID: &firstID, ExpiresAt: expiresAt},
				&model.Cart{ID: smallestCartID, UserID: &secondID, ExpiresAt: expiresAt},
				&model.Cart{ID: largestCartID, UserID: &thirdID, ExpiresAt: expiresAt},
			))

		var purged int64
		holderErr, purgeErr := runWhileHolderHolds(ctx, t, testDB,
			func(txCtx context.Context) error {
				q := query.Use(driver.Gorm(txCtx, testDB))
				_, err := q.Cart.WithContext(driver.WithQueryName(txCtx, "user.test_lock_cart")).
					Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
					Where(q.Cart.ID.Eq(heldCartID)).
					Take()
				return err
			},
			func(txCtx context.Context) error {
				q := query.Use(driver.Gorm(txCtx, testDB))
				for _, cartID := range notYetLockedCartIDs {
					if _, err := q.Cart.WithContext(driver.WithQueryName(txCtx, "user.test_lock_cart_nowait")).
						Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Options: clause.LockingOptionsNoWait}).
						Where(q.Cart.ID.Eq(cartID)).
						Take(); err != nil {
						return err
					}
				}
				return nil
			},
			func(txCtx context.Context) error {
				// 索引の順に読む計画だと、SQL が並べ替えなくても ID の順になり得るため、使わせない。
				for _, name := range []string{
					"enable_indexscan", "enable_indexonlyscan", "enable_bitmapscan", "enable_mergejoin",
				} {
					if err := testkit.SetLocal(txCtx, testDB, testkit.LocalSetting{Name: name, Value: "off"}); err != nil {
						return err
					}
				}
				var purgeErr error
				purged, purgeErr = svc.PurgeWithdrawnUsers(txCtx, ids)
				return purgeErr
			},
		)

		require.NoError(t, holderErr, "先行役が握るカートを待つ間に、それより大きい ID のカートをロックしている")
		require.NoError(t, purgeErr)
		assert.Equal(t, int64(3), purged)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最小のIDのカートを待つ間は、中央と最大のIDのカートをロックしない", func(t *testing.T) {
			t.Parallel()
			assertLocksInOrder(t, smallestCartID, middleCartID, largestCartID)
		})

		t.Run("中央のIDのカートを待つ間は、最大のIDのカートをロックしない", func(t *testing.T) {
			t.Parallel()
			assertLocksInOrder(t, middleCartID, largestCartID)
		})
	})
}

// runWhileHolding は、hold の tx を開いたまま、待ちを短く区切った別の tx で contender を走らせ、その結果を返します。
func runWhileHolding(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, hold, contender func(txCtx context.Context) error) error {
	t.Helper()

	newTxManager := func() tx.Manager {
		return driver.NewTransactionManager(
			testDB, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper(),
		)
	}
	holderTx, contenderTx := newTxManager(), newTxManager()

	var contenderErr error
	require.NoError(t, holderTx.Do(ctx, func(holderCtx context.Context) error {
		if err := hold(holderCtx); err != nil {
			return err
		}
		contenderErr = contenderTx.Do(ctx, func(txCtx context.Context) error {
			if err := testkit.SetLocal(txCtx, testDB, testkit.LocalSetting{Name: "lock_timeout", Value: "500ms"}); err != nil {
				return err
			}
			return contender(txCtx)
		})
		return nil
	}))
	return contenderErr
}

func Test_purgeCartsDoesNotLockUser(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	svc := &commandService{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("従属するカートを消す文は、ユーザーの行をロックしない", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, "race-cart-delete", "race.cart@example.com")
			t.Cleanup(func() {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), raceTestTimeout)
				defer cleanupCancel()
				q := query.Use(driver.Gorm(cleanupCtx, testDB))
				_, err := q.Cart.WithContext(driver.WithQueryName(cleanupCtx, "test.delete_carts")).Where(q.Cart.UserID.Eq(id)).Delete()
				require.NoError(t, err)
			})
			q := query.Use(driver.Gorm(ctx, testDB))
			_, err := q.User.WithContext(driver.WithQueryName(ctx, "test.delete_user_logically")).
				Where(q.User.ID.Eq(id)).
				UpdateSimple(q.User.DeletedAt.Value(time.Now()))
			require.NoError(t, err)
			createCartRow(ctx, t, testDB, id)

			var deletedCarts int64
			require.NoError(t, runWhileHolding(ctx, t, testDB,
				func(txCtx context.Context) error {
					var err error
					deletedCarts, err = svc.purgeCarts(txCtx, []uuid.UUID{id})
					return err
				},
				func(txCtx context.Context) error {
					q := query.Use(driver.Gorm(txCtx, testDB))
					_, err := q.User.WithContext(driver.WithQueryName(txCtx, "test.lock_user")).
						Where(q.User.ID.Eq(id)).
						Clauses(clause.Locking{Strength: "UPDATE"}).
						Take()
					return err
				},
			))
			assert.Equal(t, int64(1), deletedCarts)
		})
	})
}

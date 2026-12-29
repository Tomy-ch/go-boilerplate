package user

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

const raceTestTimeout = time.Minute

var errRollbackWaiterTx = xerrors.New("rollback waiter tx")

// createRaceUser は、検証用のユーザーを作り、テストの終わりに消します。
// 先に testkit.HoldSuiteSerialization を呼んでおきます。並列のサブテストでは、親ではなくサブテストの t を渡します。
// 親が占有したまま子を待つと、同じ占有を待つほかのテストが実行枠を埋めたときに、子が始まらず固まるためです。
func createRaceUser(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, repo *repository, salt, email string) uuid.UUID {
	t.Helper()

	id := uuidtestkit.NewTestFromSalt(t, salt)
	prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
	require.NoError(t, err)
	now := time.Now().UTC()

	target, err := user.New(id, user.Attributes{
		FirstName:    "Race",
		LastName:     "Target",
		Email:        email,
		Phone:        "7777777777",
		PrefectureID: prefectureID,
		City:         "新宿区",
		Street:       "9-9-9",
		PostalCode:   "160-0009",
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), raceTestTimeout)
		defer cancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.User.WithContext(driver.WithQueryName(cleanupCtx, "user.test_delete_race_user")).
			Where(q.User.ID.Eq(id)).Delete()
		require.NoError(t, cleanupErr)
	})
	require.NoError(t, repo.Create(ctx, target))

	return id
}

// runWhileHolderLocks は、先行役が LockByID で取ったロックを waiter が待つのを確かめてから、
// 先行役に write を実行させて確定し、それぞれの tx の結果を返します。
// 書き込みも行ロックを取るため、待ちを確かめるのは write の前です。
func runWhileHolderLocks(
	ctx context.Context,
	t *testing.T,
	testDB driver.DatabaseDriver,
	lockRepo *lockRepository,
	id uuid.UUID,
	write func(txCtx context.Context, locked *user.User) error,
	waiter func(txCtx context.Context) error,
) (error, error) {
	t.Helper()

	var locked *user.User
	return runWhileHolderHolds(ctx, t, testDB,
		func(txCtx context.Context) error {
			var err error
			locked, err = lockRepo.LockByID(txCtx, id)
			return err
		},
		func(txCtx context.Context) error { return write(txCtx, locked) },
		waiter,
	)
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

func updateProfile(ctx context.Context, repo *repository, locked *user.User, edit func(p *user.Profile)) error {
	p := user.Profile{
		FirstName:    locked.FirstName(),
		LastName:     locked.LastName(),
		Email:        locked.Email(),
		Phone:        locked.Phone(),
		PrefectureID: locked.PrefectureID(),
		City:         locked.City(),
		Street:       locked.Street(),
		Building:     locked.Building(),
		PostalCode:   locked.PostalCode(),
	}
	edit(&p)
	if err := locked.UpdateProfile(p, time.Now().UTC()); err != nil {
		return err
	}
	return repo.Update(ctx, locked)
}

func withdraw(ctx context.Context, repo *repository, locked *user.User) error {
	if err := locked.MarkAsDeleted(time.Now().UTC()); err != nil {
		return err
	}
	return repo.Update(ctx, locked)
}

func Test_lockSerializesWithdrawalAgainstPurchase(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tracer := observability.NewMockInfraLayerTracer(t)
	repo := &repository{tracer: tracer, db: testDB}
	lockRepo := &lockRepository{tracer: tracer, db: testDB}

	testkit.HoldSuiteSerialization(t, testDB)
	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	id := createRaceUser(ctx, t, testDB, repo, "race-withdrawal-user", "race.target@example.com")
	t.Cleanup(cancel)

	var purchaser *user.User
	withdrawalErr, purchaseErr := runWhileHolderLocks(ctx, t, testDB, lockRepo, id,
		func(txCtx context.Context, locked *user.User) error { return withdraw(txCtx, repo, locked) },
		func(txCtx context.Context) error {
			var err error
			purchaser, err = lockRepo.LockShareByID(txCtx, id)
			return err
		},
	)

	require.NoError(t, withdrawalErr)
	require.NoError(t, purchaseErr)
	assert.False(t, purchaser.IsActive())
}

func Test_updateDoesNotRestoreUserWithdrawnWhileWaiting(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在籍中に読んだユーザーの更新が退会の確定を待つと、ErrNotFoundになり退会済みの行は変わらない", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-withdrawn", "race.update.withdrawn@example.com")
			leaving, err := repo.FindByID(ctx, id)
			require.NoError(t, err)
			stale, err := repo.FindByID(ctx, id)
			require.NoError(t, err)

			readRow := func(txCtx context.Context, row *model.User) error {
				var err error
				*row, err = findUserRow(txCtx, testDB, id)
				return err
			}

			var (
				withdrawn, afterEdit           model.User
				withdrawAttempts, editAttempts int
				updateErr                      error
			)
			withdrawalErr, waiterErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					withdrawAttempts++
					if err := withdraw(txCtx, repo, leaving); err != nil {
						return err
					}
					return readRow(txCtx, &withdrawn)
				},
				func(context.Context) error { return nil },
				func(txCtx context.Context) error {
					editAttempts++
					updateErr = updateProfile(txCtx, repo, stale, func(p *user.Profile) { p.FirstName = "Stale" })
					// 書いてからエラーを返しても見つけられるよう、同じ tx の中で読む。
					if err := readRow(txCtx, &afterEdit); err != nil {
						return err
					}
					return errRollbackWaiterTx
				},
			)

			require.NoError(t, withdrawalErr)
			require.ErrorIs(t, updateErr, apperror.ErrNotFound)
			require.ErrorIs(t, waiterErr, errRollbackWaiterTx)
			assert.Equal(t, 1, withdrawAttempts)
			assert.Equal(t, 1, editAttempts)
			assert.Equal(t, withdrawn, afterEdit)
		})
	})
}

func Test_lockByIDSerializesConcurrentUserWrites(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tracer := observability.NewMockInfraLayerTracer(t)
	repo := &repository{tracer: tracer, db: testDB}
	lockRepo := &lockRepository{tracer: tracer, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先行役が書き込む前でも、後続役のLockByIDは待たされる", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-exclusive", "race.exclusive@example.com")

			firstErr, secondErr := runWhileHolderLocks(ctx, t, testDB, lockRepo, id,
				func(context.Context, *user.User) error { return nil },
				func(txCtx context.Context) error {
					_, err := lockRepo.LockByID(txCtx, id)
					return err
				},
			)
			require.NoError(t, firstErr)
			require.NoError(t, secondErr)
		})

		t.Run("別々の項目を同時に更新した場合、両方の変更が残る", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-distinct", "race.distinct@example.com")

			firstErr, secondErr := runWhileHolderLocks(ctx, t, testDB, lockRepo, id,
				func(txCtx context.Context, locked *user.User) error {
					return updateProfile(txCtx, repo, locked, func(p *user.Profile) { p.LastName = "First" })
				},
				func(txCtx context.Context) error {
					locked, err := lockRepo.LockByID(txCtx, id)
					if err != nil {
						return err
					}
					return updateProfile(txCtx, repo, locked, func(p *user.Profile) { p.City = "渋谷区" })
				},
			)
			require.NoError(t, firstErr)
			require.NoError(t, secondErr)

			actual, err := repo.FindByID(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, "First", actual.LastName())
			assert.Equal(t, "渋谷区", actual.City())
		})

		t.Run("同じ項目を同時に更新した場合、後からロックを取った側の値が残る", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-same", "race.same@example.com")

			firstErr, secondErr := runWhileHolderLocks(ctx, t, testDB, lockRepo, id,
				func(txCtx context.Context, locked *user.User) error {
					return updateProfile(txCtx, repo, locked, func(p *user.Profile) { p.LastName = "First" })
				},
				func(txCtx context.Context) error {
					locked, err := lockRepo.LockByID(txCtx, id)
					if err != nil {
						return err
					}
					return updateProfile(txCtx, repo, locked, func(p *user.Profile) { p.LastName = "Second" })
				},
			)
			require.NoError(t, firstErr)
			require.NoError(t, secondErr)

			actual, err := repo.FindByID(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, "Second", actual.LastName())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会の確定を待った更新は、ErrNotFoundを返す", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-withdrawn", "race.withdrawn@example.com")

			withdrawalErr, updateErr := runWhileHolderLocks(ctx, t, testDB, lockRepo, id,
				func(txCtx context.Context, locked *user.User) error { return withdraw(txCtx, repo, locked) },
				func(txCtx context.Context) error {
					locked, err := lockRepo.LockByID(txCtx, id)
					if err != nil {
						return err
					}
					return updateProfile(txCtx, repo, locked, func(p *user.Profile) { p.LastName = "Late" })
				},
			)
			require.NoError(t, withdrawalErr)
			require.ErrorIs(t, updateErr, apperror.ErrNotFound)
		})
	})
}

func Test_purgeByIDsLocksCartsInIDOrder(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	smallestCartID := parseUUID(t, "eeeeeeee-4444-4000-8000-0000000000f1")
	middleCartID := parseUUID(t, "eeeeeeee-4444-4000-8000-0000000000f2")
	largestCartID := parseUUID(t, "eeeeeeee-4444-4000-8000-0000000000f3")

	assertLocksInOrder := func(t *testing.T, heldCartID uuid.UUID, notYetLockedCartIDs ...uuid.UUID) {
		t.Helper()
		testkit.HoldSuiteSerialization(t, testDB)
		ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cancel()

		firstID := createRaceUser(ctx, t, testDB, repo, "race-purge-user-1", "race.purge1@example.com")
		secondID := createRaceUser(ctx, t, testDB, repo, "race-purge-user-2", "race.purge2@example.com")
		thirdID := createRaceUser(ctx, t, testDB, repo, "race-purge-user-3", "race.purge3@example.com")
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
				var purgeByIDsErr error
				purged, purgeByIDsErr = repo.PurgeByIDs(txCtx, ids)
				return purgeByIDsErr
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

func assertPgError(t *testing.T, err error, code, constraint string) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, code, pgErr.Code)
	assert.Equal(t, constraint, pgErr.ConstraintName)
}

func Test_lockStrength(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tracer := observability.NewMockInfraLayerTracer(t)
	repo := &repository{tracer: tracer, db: testDB}
	lockRepo := &lockRepository{tracer: tracer, db: testDB}
	lockExclusive := func(id uuid.UUID) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := lockRepo.LockByID(ctx, id)
			return err
		}
	}
	lockShare := func(id uuid.UUID) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := lockRepo.LockShareByID(ctx, id)
			return err
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じユーザーの共有ロックは、先行のトランザクションが終わる前に取れる", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-share-share", "race.share@example.com")

			require.NoError(t, runWhileHolding(ctx, t, testDB, lockShare(id), lockShare(id)))
		})

		t.Run("従属するカートを消す文は、ユーザーの行をロックしない", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-cart-delete", "race.cart@example.com")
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
					deletedCarts, err = repo.purgeCarts(txCtx, []uuid.UUID{id})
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

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("排他ロックの待ちが時間切れになると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-exclusive-timeout", "race.exclusive.timeout@example.com")

			err := runWhileHolding(ctx, t, testDB, lockExclusive(id), lockExclusive(id))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertPgError(t, err, "55P03", "")
		})

		t.Run("共有ロックの待ちが時間切れになると、ErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-share-timeout", "race.share.timeout@example.com")

			err := runWhileHolding(ctx, t, testDB, lockExclusive(id), lockShare(id))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assertPgError(t, err, "55P03", "")
		})
	})
}

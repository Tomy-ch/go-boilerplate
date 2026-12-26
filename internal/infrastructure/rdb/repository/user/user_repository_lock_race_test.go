package user

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const raceTestTimeout = time.Minute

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
		cleanupCtx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cancel()
		_, cleanupErr := driver.New(cleanupCtx, testDB).Exec(cleanupCtx, "DELETE FROM users WHERE id = $1", id)
		require.NoError(t, cleanupErr)
	})
	require.NoError(t, repo.Create(ctx, target))

	return id
}

// runWhileHolderLocks は、holder が取ったロックを waiter が待つのを確かめてから holder の tx を確定し、
// それぞれの tx の結果を返します。2 本の tx を同時に生かすため、testkit.WithinTx の外で呼びます。
// 他パッケージの CASCADE TRUNCATE を防ぐため、ユーザーの作成より前に testkit.HoldSuiteSerialization を呼び、
// 両方の tx が終わるまで占有を保ってください。
func runWhileHolderLocks(
	ctx context.Context,
	t *testing.T,
	testDB driver.DatabaseDriver,
	holder, waiter func(txCtx context.Context) error,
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
			if err := testkit.SendBackendPID(txCtx, driver.New(txCtx, testDB), waiterPID); err != nil {
				return err
			}
			return waiter(txCtx)
		})
	}()

	holderErr := holderTx.Do(ctx, func(txCtx context.Context) error {
		if err := holder(txCtx); err != nil {
			return err
		}
		signalLockHeld()
		return testkit.WaitUntilBlocked(txCtx, driver.New(txCtx, testDB), waiterPID, waiterEnd)
	})
	signalLockHeld()
	<-waiterEnd

	return holderErr, waiterErr
}

func updateLocked(ctx context.Context, repo *repository, lockRepo *lockRepository, id uuid.UUID, edit func(p *user.Profile)) error {
	u, err := lockRepo.LockByID(ctx, id)
	if err != nil {
		return err
	}
	p := user.Profile{
		FirstName:    u.FirstName(),
		LastName:     u.LastName(),
		Email:        u.Email(),
		Phone:        u.Phone(),
		PrefectureID: u.PrefectureID(),
		City:         u.City(),
		Street:       u.Street(),
		Building:     u.Building(),
		PostalCode:   u.PostalCode(),
	}
	edit(&p)
	if err = u.UpdateProfile(p, time.Now().UTC()); err != nil {
		return err
	}
	return repo.Update(ctx, u)
}

func withdrawLocked(ctx context.Context, repo *repository, lockRepo *lockRepository, id uuid.UUID) error {
	u, err := lockRepo.LockByID(ctx, id)
	if err != nil {
		return err
	}
	if err = u.MarkAsDeleted(time.Now().UTC()); err != nil {
		return err
	}
	return repo.Update(ctx, u)
}

func Test_lockSerializesWithdrawalAgainstPurchase(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 占有する範囲は runWhileHolderLocks を参照。
	testkit.HoldSuiteSerialization(t, testDB)

	tracer := observability.NewMockInfraLayerTracer(t)
	repo := &repository{tracer: tracer, db: testDB}
	lockRepo := &lockRepository{tracer: tracer, db: testDB}

	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	defer cancel()
	id := createRaceUser(ctx, t, testDB, repo, "race-withdrawal-user", "race.target@example.com")

	var purchaser *user.User
	withdrawalErr, purchaseErr := runWhileHolderLocks(ctx, t, testDB,
		func(txCtx context.Context) error { return withdrawLocked(txCtx, repo, lockRepo, id) },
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

func Test_lockByIDSerializesConcurrentUserWrites(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	// 占有する範囲は runWhileHolderLocks を参照。
	testkit.HoldSuiteSerialization(t, testDB)

	tracer := observability.NewMockInfraLayerTracer(t)
	repo := &repository{tracer: tracer, db: testDB}
	lockRepo := &lockRepository{tracer: tracer, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別々の項目を同時に更新した場合、両方の変更が残る", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-distinct", "race.distinct@example.com")

			firstErr, secondErr := runWhileHolderLocks(ctx, t, testDB,
				func(txCtx context.Context) error {
					return updateLocked(txCtx, repo, lockRepo, id, func(p *user.Profile) { p.LastName = "First" })
				},
				func(txCtx context.Context) error {
					return updateLocked(txCtx, repo, lockRepo, id, func(p *user.Profile) { p.City = "渋谷区" })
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
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-same", "race.same@example.com")

			firstErr, secondErr := runWhileHolderLocks(ctx, t, testDB,
				func(txCtx context.Context) error {
					return updateLocked(txCtx, repo, lockRepo, id, func(p *user.Profile) { p.LastName = "First" })
				},
				func(txCtx context.Context) error {
					return updateLocked(txCtx, repo, lockRepo, id, func(p *user.Profile) { p.LastName = "Second" })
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
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			id := createRaceUser(ctx, t, testDB, repo, "race-update-withdrawn", "race.withdrawn@example.com")

			withdrawalErr, updateErr := runWhileHolderLocks(ctx, t, testDB,
				func(txCtx context.Context) error { return withdrawLocked(txCtx, repo, lockRepo, id) },
				func(txCtx context.Context) error {
					return updateLocked(txCtx, repo, lockRepo, id, func(p *user.Profile) { p.LastName = "Late" })
				},
			)
			require.NoError(t, withdrawalErr)
			require.ErrorIs(t, updateErr, apperror.ErrNotFound)
		})
	})
}

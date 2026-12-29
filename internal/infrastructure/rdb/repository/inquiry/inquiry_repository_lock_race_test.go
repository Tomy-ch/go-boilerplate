package inquiry

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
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
	"gorm.io/gen"
)

const raceTestTimeout = time.Minute

var errRollbackHolderTx = xerrors.New("rollback holder tx")

func newRaceTxManager(t *testing.T, testDB driver.DatabaseDriver) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		testDB,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)
}

// beginRace は、スイートの直列化を占有してから、検証の制限時間を始めます。
// 順を逆にすると、占有を待つ時間が制限時間に含まれます。
func beginRace(t *testing.T, testDB driver.DatabaseDriver) context.Context {
	t.Helper()

	testkit.HoldSuiteSerialization(t, testDB)
	ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

// takeUserWithoutInquiry は、問い合わせを持たない利用者を選びます。
func takeUserWithoutInquiry(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver) uuid.UUID {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, testDB))
	row, err := q.User.WithContext(driver.WithQueryName(ctx, "inquiry.test_take_user_without_inquiry")).
		Not(gen.Exists(q.Inquiry.WithContext(ctx).Where(q.Inquiry.UserID.EqCol(q.User.ID)))).
		Order(q.User.ID).
		Take()
	require.NoError(t, err)
	return row.ID
}

// newRaceCandidate は、確定させる検証用の問い合わせの候補を組み立て、テストの終わりにその ID の行を消します。
// 先に beginRace を呼んでおきます。
func newRaceCandidate(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, userID uuid.UUID) *domaininquiry.Inquiry {
	t.Helper()

	candidate, err := domaininquiry.New(mustNewUUID(t), domaininquiry.Attributes{UserID: userID})
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), raceTestTimeout)
		defer cancel()
		q := query.Use(driver.Gorm(cleanupCtx, testDB))
		_, cleanupErr := q.Inquiry.WithContext(driver.WithQueryName(cleanupCtx, "inquiry.test_delete_candidate")).
			Where(q.Inquiry.ID.Eq(candidate.ID())).Delete()
		require.NoError(t, cleanupErr)
	})
	return candidate
}

func createRaceInquiry(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, repo *repository) *domaininquiry.Inquiry {
	t.Helper()

	candidate := newRaceCandidate(ctx, t, testDB, takeUserWithoutInquiry(ctx, t, testDB))
	created, err := repo.CreateIfAbsent(ctx, candidate)
	require.NoError(t, err)
	require.Equal(t, candidate.ID(), created.ID())
	return created
}

// appendAt は、i へ 1 通追加し、追加後の更新日時とともに永続化します。
func appendAt(ctx context.Context, repo *repository, i *domaininquiry.Inquiry, sequence int64, now time.Time) error {
	messageID, err := uuid.New()
	if err != nil {
		return err
	}
	author, err := domaininquiry.NewAuthor(domaininquiry.AuthorKindUser, i.UserID())
	if err != nil {
		return err
	}
	m, err := i.AppendMessage(messageID, domaininquiry.MessageAttributes{
		Author: author, Body: "本文", Sequence: sequence,
	}, now)
	if err != nil {
		return err
	}
	if err := repo.CreateMessage(ctx, i.ID(), m); err != nil {
		return err
	}
	return repo.Update(ctx, i)
}

// runWhileHolderHolds は、先行役が hold で取ったロックを waiter が待つのを確かめてから、先行役に write を
// 実行させて確定し、それぞれの tx の結果を返します。
// 書き込みも行ロックを取るため、待ちを確かめるのは write の前です。
// どちらの tx も 1 回で終わることを確かめます。デッドロックは tx が再試行するので、結果だけでは分かりません。
func runWhileHolderHolds(
	ctx context.Context,
	t *testing.T,
	testDB driver.DatabaseDriver,
	hold, write, waiter func(txCtx context.Context) error,
) (error, error) {
	t.Helper()

	holderTx, waiterTx := newRaceTxManager(t, testDB), newRaceTxManager(t, testDB)

	var (
		lockHeld  = make(chan struct{})
		waiterPID = make(chan int, 1)
		waiterEnd = make(chan struct{})
		waiterErr error

		holderAttempts, waiterAttempts int
	)
	signalLockHeld := sync.OnceFunc(func() { close(lockHeld) })

	go func() {
		defer close(waiterEnd)
		<-lockHeld
		waiterErr = waiterTx.Do(ctx, func(txCtx context.Context) error {
			waiterAttempts++
			if err := testkit.SendBackendPID(txCtx, testDB, waiterPID); err != nil {
				return err
			}
			return waiter(txCtx)
		})
	}()

	holderErr := holderTx.Do(ctx, func(txCtx context.Context) error {
		holderAttempts++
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
	assert.Equal(t, 1, holderAttempts)
	assert.Equal(t, 1, waiterAttempts)

	return holderErr, waiterErr
}

func Test_lockKeepsUpdatedAtAcrossConcurrentAppends(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先行役が書き込む前でも、後続役のLockByIDは待たされる", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			target := createRaceInquiry(ctx, t, testDB, repo)
			lock := func(txCtx context.Context) error {
				_, err := repo.LockByID(txCtx, target.ID())
				return err
			}

			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				lock, func(context.Context) error { return nil }, lock,
			)

			require.NoError(t, firstErr)
			require.NoError(t, secondErr)
		})

		t.Run("既にある問い合わせを返したCreateIfAbsentも、LockByIDを待たせる", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			target := createRaceInquiry(ctx, t, testDB, repo)
			candidate := newRaceCandidate(ctx, t, testDB, target.UserID())

			var joined *domaininquiry.Inquiry
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					var err error
					joined, err = repo.CreateIfAbsent(txCtx, candidate)
					return err
				},
				func(context.Context) error { return nil },
				func(txCtx context.Context) error {
					_, err := repo.LockByID(txCtx, target.ID())
					return err
				},
			)

			require.NoError(t, firstErr)
			require.NoError(t, secondErr)
			assert.Equal(t, target.ID(), joined.ID())
		})

		t.Run("LockByIDを待ったCreateIfAbsentは、先に確定した問い合わせと更新日時を返す", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			target := createRaceInquiry(ctx, t, testDB, repo)
			candidate := newRaceCandidate(ctx, t, testDB, target.UserID())
			ahead := target.UpdatedAt().Add(2 * time.Second)

			var held, joined *domaininquiry.Inquiry
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					var err error
					held, err = repo.LockByID(txCtx, target.ID())
					return err
				},
				func(txCtx context.Context) error { return appendAt(txCtx, repo, held, 1, ahead) },
				func(txCtx context.Context) error {
					var err error
					joined, err = repo.CreateIfAbsent(txCtx, candidate)
					return err
				},
			)

			require.NoError(t, firstErr)
			require.NoError(t, secondErr)
			assert.Equal(t, target.ID(), joined.ID())
			assert.True(t, target.CreatedAt().Equal(joined.CreatedAt()))
			assert.True(t, ahead.Equal(joined.UpdatedAt()))
		})

		t.Run("待っている間に確定した更新日時より遅れた時計で追加しても、更新日時は後退しない", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			target := createRaceInquiry(ctx, t, testDB, repo)
			ahead := target.UpdatedAt().Add(2 * time.Second)
			behind := target.UpdatedAt().Add(time.Second)

			var held *domaininquiry.Inquiry
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					var lerr error
					held, lerr = repo.LockByID(txCtx, target.ID())
					return lerr
				},
				func(txCtx context.Context) error { return appendAt(txCtx, repo, held, 1, ahead) },
				func(txCtx context.Context) error {
					locked, lerr := repo.LockByID(txCtx, target.ID())
					if lerr != nil {
						return lerr
					}
					return appendAt(txCtx, repo, locked, 2, behind)
				},
			)
			require.NoError(t, firstErr)
			require.NoError(t, secondErr)

			stored, err := repo.FindByID(ctx, target.ID())
			require.NoError(t, err)
			assert.True(t, ahead.Equal(stored.UpdatedAt()), "更新日時が %s から %s へ変わった", ahead, stored.UpdatedAt())
			messages, err := repo.ListMessages(ctx, target.ID(), domaininquiry.HistoryParams{UpToSequence: 2, Limit: 3})
			require.NoError(t, err)
			assert.Len(t, messages, 2)
		})

		t.Run("最初の投稿が競合した場合、後の作成は待たされ、先に確定した更新日時から後退しない", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			userID := takeUserWithoutInquiry(ctx, t, testDB)
			first := newRaceCandidate(ctx, t, testDB, userID)
			second := newRaceCandidate(ctx, t, testDB, userID)

			var created, joined *domaininquiry.Inquiry
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					var cerr error
					created, cerr = repo.CreateIfAbsent(txCtx, first)
					return cerr
				},
				func(txCtx context.Context) error {
					return appendAt(txCtx, repo, created, 1, created.CreatedAt().Add(2*time.Second))
				},
				func(txCtx context.Context) error {
					var cerr error
					joined, cerr = repo.CreateIfAbsent(txCtx, second)
					if cerr != nil {
						return cerr
					}
					return appendAt(txCtx, repo, joined, 2, joined.CreatedAt().Add(time.Second))
				},
			)
			require.NoError(t, firstErr)
			require.NoError(t, secondErr)

			assert.Equal(t, first.ID(), joined.ID())
			ahead := created.CreatedAt().Add(2 * time.Second)
			stored, err := repo.FindByID(ctx, first.ID())
			require.NoError(t, err)
			assert.True(t, ahead.Equal(stored.UpdatedAt()), "更新日時が %s から %s へ変わった", ahead, stored.UpdatedAt())
		})
	})
}

func Test_createIfAbsentSucceedsAfterConcurrentRollback(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先の作成が取り消されると、待っていた作成が自分の問い合わせを1件だけ登録する", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			userID := takeUserWithoutInquiry(ctx, t, testDB)
			first := newRaceCandidate(ctx, t, testDB, userID)
			second := newRaceCandidate(ctx, t, testDB, userID)

			var created *domaininquiry.Inquiry
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					_, cerr := repo.CreateIfAbsent(txCtx, first)
					return cerr
				},
				func(context.Context) error { return errRollbackHolderTx },
				func(txCtx context.Context) error {
					var cerr error
					created, cerr = repo.CreateIfAbsent(txCtx, second)
					return cerr
				},
			)
			require.ErrorIs(t, firstErr, errRollbackHolderTx)
			require.NoError(t, secondErr)

			assert.Equal(t, second.ID(), created.ID())
			q := query.Use(driver.Gorm(ctx, testDB))
			stored, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_find_by_user")).
				Where(q.Inquiry.UserID.Eq(userID)).Find()
			require.NoError(t, err)
			require.Len(t, stored, 1)
			assert.Equal(t, second.ID(), stored[0].ID)
		})
	})
}

func Test_unlockedReadOverwritesConcurrentUpdatedAt(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対照: ロックせずに読んだ集約で追加すると、Updateは条件なしに書くため、間に確定した更新日時を古い値で上書きする", func(t *testing.T) {
			t.Parallel()
			ctx := beginRace(t, testDB)
			target := createRaceInquiry(ctx, t, testDB, repo)
			ahead := target.UpdatedAt().Add(2 * time.Second)
			behind := target.UpdatedAt().Add(time.Second)

			require.NoError(t, newRaceTxManager(t, testDB).Do(ctx, func(txCtx context.Context) error {
				stale, ferr := repo.FindByID(txCtx, target.ID())
				if ferr != nil {
					return ferr
				}
				// txCtx ではなく ctx を渡し、別の接続の tx として先に確定させる。
				if derr := newRaceTxManager(t, testDB).Do(ctx, func(otherCtx context.Context) error {
					locked, lerr := repo.LockByID(otherCtx, target.ID())
					if lerr != nil {
						return lerr
					}
					return appendAt(otherCtx, repo, locked, 1, ahead)
				}); derr != nil {
					return derr
				}
				return appendAt(txCtx, repo, stale, 2, behind)
			}))

			stored, err := repo.FindByID(ctx, target.ID())
			require.NoError(t, err)
			assert.True(t, behind.Equal(stored.UpdatedAt()), "更新日時が %s ではなく %s になった", behind, stored.UpdatedAt())
		})
	})
}

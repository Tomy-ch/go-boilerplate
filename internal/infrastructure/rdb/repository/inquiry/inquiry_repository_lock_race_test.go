package inquiry

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/tx"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const raceTestTimeout = time.Minute

func newRaceTxManager(t *testing.T, testDB driver.DatabaseDriver) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		testDB,
		config.NewDatabaseConfig(config.MockConfigForTest(t)),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)
}

// newRaceCandidate は、確定させる検証用の問い合わせの候補を組み立て、テストの終わりに消します。
// 先に testkit.HoldSuiteSerialization を呼んでおきます。
func newRaceCandidate(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver) *domaininquiry.Inquiry {
	t.Helper()

	candidate, err := domaininquiry.New(mustNewUUID(t), domaininquiry.Attributes{UserID: takeSeedUser(ctx, t, testDB, 0)})
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), raceTestTimeout)
		defer cancel()
		_, cleanupErr := driver.New(cleanupCtx, testDB).
			Exec(cleanupCtx, "DELETE FROM inquiries WHERE user_id = $1", candidate.UserID())
		require.NoError(t, cleanupErr)
	})
	return candidate
}

// appendAt は、i へ 1 通追加し、追加後の更新日時とともに永続化します。
func appendAt(ctx context.Context, t *testing.T, repo *repository, i *domaininquiry.Inquiry, sequence int64, now time.Time) error {
	t.Helper()

	author, err := domaininquiry.NewAuthor(domaininquiry.AuthorKindUser, i.UserID())
	if err != nil {
		return err
	}
	m, err := i.AppendMessage(mustNewUUID(t), domaininquiry.MessageAttributes{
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
		if err := hold(txCtx); err != nil {
			return err
		}
		signalLockHeld()
		if err := testkit.WaitUntilBlocked(txCtx, driver.New(txCtx, testDB), waiterPID, waiterEnd); err != nil {
			return err
		}
		return write(txCtx)
	})
	signalLockHeld()
	<-waiterEnd

	return holderErr, waiterErr
}

func Test_lockKeepsUpdatedAtAcrossConcurrentAppends(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待っている間に確定した更新日時より遅れた時計で追加しても、更新日時は後退しない", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			testkit.HoldSuiteSerialization(t, testDB)
			target, err := repo.CreateIfAbsent(ctx, newRaceCandidate(ctx, t, testDB))
			require.NoError(t, err)
			ahead := target.UpdatedAt().Add(2 * time.Second)
			behind := target.UpdatedAt().Add(time.Second)

			var held *domaininquiry.Inquiry
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					var lerr error
					held, lerr = repo.LockByID(txCtx, target.ID())
					return lerr
				},
				func(txCtx context.Context) error { return appendAt(txCtx, t, repo, held, 1, ahead) },
				func(txCtx context.Context) error {
					locked, lerr := repo.LockByID(txCtx, target.ID())
					if lerr != nil {
						return lerr
					}
					return appendAt(txCtx, t, repo, locked, 2, behind)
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
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			testkit.HoldSuiteSerialization(t, testDB)
			first := newRaceCandidate(ctx, t, testDB)
			second, err := domaininquiry.New(mustNewUUID(t), domaininquiry.Attributes{UserID: first.UserID()})
			require.NoError(t, err)

			var (
				created *domaininquiry.Inquiry
				joined  *domaininquiry.Inquiry
				ahead   time.Time
			)
			firstErr, secondErr := runWhileHolderHolds(ctx, t, testDB,
				func(txCtx context.Context) error {
					var cerr error
					created, cerr = repo.CreateIfAbsent(txCtx, first)
					return cerr
				},
				func(txCtx context.Context) error {
					ahead = created.UpdatedAt().Add(2 * time.Second)
					return appendAt(txCtx, t, repo, created, 1, ahead)
				},
				func(txCtx context.Context) error {
					var cerr error
					joined, cerr = repo.CreateIfAbsent(txCtx, second)
					if cerr != nil {
						return cerr
					}
					return appendAt(txCtx, t, repo, joined, 2, ahead.Add(-time.Second))
				},
			)
			require.NoError(t, firstErr)
			require.NoError(t, secondErr)

			assert.Equal(t, first.ID(), joined.ID())
			stored, err := repo.FindByID(ctx, first.ID())
			require.NoError(t, err)
			assert.True(t, ahead.Equal(stored.UpdatedAt()), "更新日時が %s から %s へ変わった", ahead, stored.UpdatedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックせずに読んだ集約で追加すると、間に確定した更新日時が後退する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			testkit.HoldSuiteSerialization(t, testDB)
			target, err := repo.CreateIfAbsent(ctx, newRaceCandidate(ctx, t, testDB))
			require.NoError(t, err)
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
					return appendAt(otherCtx, t, repo, locked, 1, ahead)
				}); derr != nil {
					return derr
				}
				return appendAt(txCtx, t, repo, stale, 2, behind)
			}))

			stored, err := repo.FindByID(ctx, target.ID())
			require.NoError(t, err)
			assert.True(t, behind.Equal(stored.UpdatedAt()))
		})
	})
}

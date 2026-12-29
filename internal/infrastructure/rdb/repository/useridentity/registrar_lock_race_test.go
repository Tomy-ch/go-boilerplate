package useridentity

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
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
)

const raceTestTimeout = time.Minute

var errRollbackRaceTx = xerrors.New("rollback race tx")

// identityRace は、同じ issuer と subject を取り合う 2 人の登録です。
type identityRace struct {
	db              driver.DatabaseDriver
	registrar       *registrar
	issuer, subject string
	first, second   uuid.UUID
}

func newIdentityRace(t *testing.T, testDB driver.DatabaseDriver, salt string) identityRace {
	t.Helper()

	r := identityRace{
		db:        testDB,
		registrar: &registrar{tracer: observability.NewMockInfraLayerTracer(t), db: testDB},
		issuer:    "https://registrar-race.example.com/" + salt,
		subject:   "user-" + salt,
		first:     uuidtestkit.NewTestFromSalt(t, salt+"-first"),
		second:    uuidtestkit.NewTestFromSalt(t, salt+"-second"),
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
		defer cancel()
		q := query.Use(driver.Gorm(ctx, testDB))
		_, err := q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user_identity.test_delete_by_user")).
			Where(q.UserIdentity.UserID.In(r.first, r.second)).Delete()
		require.NoError(t, err)
		_, err = q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user_identity.test_delete_by_subject")).
			Where(q.UserIdentity.Issuer.Eq(r.issuer), q.UserIdentity.Subject.Eq(r.subject)).Delete()
		require.NoError(t, err)
		_, err = q.User.WithContext(driver.WithQueryName(ctx, "user_identity.test_delete_users")).
			Where(q.User.ID.In(r.first, r.second)).Delete()
		require.NoError(t, err)
	})

	return r
}

// createUser は、メールアドレスを利用者ごとに変えます。同じにすると、外部 ID より先に users の一意制約で待つためです。
func (r identityRace) createUser(ctx context.Context, userID uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, r.db))
	prefecture, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "user_identity.test_take_prefecture")).
		Order(q.Prefecture.ID).Take()
	if err != nil {
		return err
	}

	return q.User.WithContext(driver.WithQueryName(ctx, "user_identity.test_insert_user")).
		Omit(q.User.CreatedAt, q.User.UpdatedAt).
		Create(&model.User{
			ID: userID, FirstName: "花子", LastName: "登録", Email: userID.String() + "@example.com", Phone: "000-0000",
			PrefectureID: prefecture.ID, City: "市区町村", Street: "1-1", PostalCode: "000-0000",
		})
}

// run は、後続の登録が先行の tx を待っているのを確かめてから、先行の tx を outcome の結果で終わらせます。
func (r identityRace) run(ctx context.Context, t *testing.T, outcome error) (error, error) {
	t.Helper()

	newTxManager := func() tx.Manager {
		return driver.NewTransactionManager(
			r.db,
			config.NewDatabaseConfig(config.MockConfigForTest(t, func(l *config.Loader) { l.Database.TxMaxRetries = 1 })),
			logging.NewTestLogger(t),
			system.NewSleeper(),
		)
	}
	firstTx, secondTx := newTxManager(), newTxManager()

	var (
		registered = make(chan struct{})
		secondPID  = make(chan int, 1)
		secondEnd  = make(chan struct{})
		secondErr  error
	)
	signalRegistered := sync.OnceFunc(func() { close(registered) })

	go func() {
		defer close(secondEnd)
		<-registered
		secondErr = secondTx.Do(ctx, func(txCtx context.Context) error {
			if err := r.createUser(txCtx, r.second); err != nil {
				return err
			}
			if err := testkit.SendBackendPID(txCtx, r.db, secondPID); err != nil {
				return err
			}
			return r.registrar.Register(txCtx, r.second, r.issuer, r.subject)
		})
	}()

	firstErr := firstTx.Do(ctx, func(txCtx context.Context) error {
		if err := r.createUser(txCtx, r.first); err != nil {
			return err
		}
		if err := r.registrar.Register(txCtx, r.first, r.issuer, r.subject); err != nil {
			return err
		}
		signalRegistered()
		if err := testkit.WaitUntilBlocked(txCtx, r.db, secondPID, secondEnd); err != nil {
			return err
		}
		return outcome
	})
	signalRegistered()
	<-secondEnd

	return firstErr, secondErr
}

func (r identityRace) assertOnlyRegistered(ctx context.Context, t *testing.T, want uuid.UUID) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, r.db))
	linked, err := q.UserIdentity.WithContext(driver.WithQueryName(ctx, "user_identity.test_find_identities")).
		Where(q.UserIdentity.UserID.In(r.first, r.second)).Find()
	require.NoError(t, err)
	users, err := q.User.WithContext(driver.WithQueryName(ctx, "user_identity.test_find_users")).
		Where(q.User.ID.In(r.first, r.second)).Find()
	require.NoError(t, err)
	require.Len(t, linked, 1)
	assert.Equal(t, want, linked[0].UserID)
	assert.Equal(t, r.issuer, linked[0].Issuer)
	assert.Equal(t, r.subject, linked[0].Subject)
	require.Len(t, users, 1)
	assert.Equal(t, want, users[0].ID)
}

func Test_registerSerializesSameIdentity(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ外部IDの先の登録が取り消されると、待っていた登録が成功する", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			race := newIdentityRace(t, testDB, "race-rolled-back")

			firstErr, secondErr := race.run(ctx, t, errRollbackRaceTx)

			require.ErrorIs(t, firstErr, errRollbackRaceTx)
			require.NoError(t, secondErr)
			race.assertOnlyRegistered(ctx, t, race.second)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ外部IDの先の登録が確定すると、待っていた登録はErrConflictになり利用者の行も残らない", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithTimeout(context.Background(), raceTestTimeout)
			defer cancel()
			race := newIdentityRace(t, testDB, "race-committed")

			firstErr, secondErr := race.run(ctx, t, nil)

			require.NoError(t, firstErr)
			require.ErrorIs(t, secondErr, apperror.ErrConflict)
			var pgErr *pgconn.PgError
			require.ErrorAs(t, secondErr, &pgErr)
			assert.Equal(t, "user_identities_issuer_subject_unique", pgErr.ConstraintName)
			race.assertOnlyRegistered(ctx, t, race.first)
		})
	})
}

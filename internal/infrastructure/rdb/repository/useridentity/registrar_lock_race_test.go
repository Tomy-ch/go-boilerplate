package useridentity

import (
	"context"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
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
		db := driver.New(ctx, testDB)
		_, err := db.Exec(ctx, "DELETE FROM user_identities WHERE user_id = ANY($1) OR (issuer = $2 AND subject = $3)",
			[]uuid.UUID{r.first, r.second}, r.issuer, r.subject)
		require.NoError(t, err)
		_, err = db.Exec(ctx, "DELETE FROM users WHERE id = ANY($1)", []uuid.UUID{r.first, r.second})
		require.NoError(t, err)
	})

	return r
}

// createUser は、メールアドレスを利用者ごとに変えます。同じにすると、外部 ID より先に users の一意制約で待つためです。
func (r identityRace) createUser(ctx context.Context, userID uuid.UUID) error {
	_, err := driver.New(ctx, r.db).Exec(ctx,
		"INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code) "+
			"SELECT $1, '花子', '登録', $2, '000-0000', p.id, '市区町村', '1-1', '000-0000' FROM prefectures AS p ORDER BY p.id LIMIT 1",
		userID, userID.String()+"@example.com")
	return err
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
			if err := testkit.SendBackendPID(txCtx, driver.New(txCtx, r.db), secondPID); err != nil {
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
		if err := testkit.WaitUntilBlocked(txCtx, driver.New(txCtx, r.db), secondPID, secondEnd); err != nil {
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

	db := driver.New(ctx, r.db)
	both := []uuid.UUID{r.first, r.second}
	var linked, users []string
	require.NoError(t, db.QueryRow(ctx,
		"SELECT COALESCE(ARRAY_AGG(CONCAT_WS(' ', user_id, issuer, subject)), '{}') FROM user_identities WHERE user_id = ANY($1)", both,
	).Scan(&linked))
	require.NoError(t, db.QueryRow(ctx,
		"SELECT COALESCE(ARRAY_AGG(id::text), '{}') FROM users WHERE id = ANY($1)", both,
	).Scan(&users))
	assert.Equal(t, []string{want.String() + " " + r.issuer + " " + r.subject}, linked)
	assert.Equal(t, []string{want.String()}, users)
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

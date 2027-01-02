package idempotency

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	mock_driver "go-boilerplate/internal/infrastructure/rdb/driver/mock"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	mock_idempotency "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	"go-boilerplate/internal/usecase/boundary/tx"
	idempotencyuc "go-boilerplate/internal/usecase/idempotency"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	// 接続の番号と設定は表に無いので、DAO では読めない。
	readSessionSQL = "SELECT pg_backend_pid() AS pid, current_setting('lock_timeout') AS lock_timeout"
	// 設定を戻す文は、DAO では書けない。
	resetLockTimeoutSQL = "RESET lock_timeout"
	// Claim は ID を DB の既定値に任せるので、同じ ID にするには表の定義を変える。DDL は DAO では書けない。
	fixKeyIDSQL = "ALTER TABLE idempotency_keys ALTER COLUMN id SET DEFAULT '00000000-0000-4000-8000-000000000001'"
	// xmin は PostgreSQL が持つ列で、DAO には無い。
	countOwnRowsSQL = `SELECT
		(SELECT count(*) FROM idempotency_keys WHERE scope = $1 AND xmin = pg_current_xact_id()::xid)
		+ (SELECT count(*) FROM realtime_stream_sequences WHERE stream_id = $1 AND xmin = pg_current_xact_id()::xid)`
)

// errHolderRollback は、ロック競合テストで保持側 tx を最後にロールバックさせるための sentinel です。
var errHolderRollback = xerrors.New("rollback holder tx for test")

// errSubjectRollback は、lock_timeout 復元テストで業務側 tx を行を残さず終えるための sentinel です。
var errSubjectRollback = xerrors.New("rollback subject tx for test")

type session struct {
	PID         int    `gorm:"column:pid"`
	LockTimeout string `gorm:"column:lock_timeout"`
}

// observedStore は、送った文を記録する store と、その tx の管理です。
type observedStore struct {
	*store

	txm     tx.Manager
	queries []testkit.ObservedQuery
	// after は、名前の付いた文が終わるたびに呼びます。
	after func(name string)
}

func newObservedStore(t *testing.T, edits ...func(*config.Loader)) *observedStore {
	t.Helper()

	o := &observedStore{after: func(string) {}}
	db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) {
		o.queries = append(o.queries, q)
		o.after(q.Name)
	}, edits...)
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	o.store = &store{tracer: observability.NewMockInfraLayerTracer(t), db: db}
	o.txm = driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	return o
}

// newIsolatedStore は、tables だけがある専用スキーマにつながる store と、その tx の管理を作ります。
func newIsolatedStore(t *testing.T, tables ...string) (*store, tx.Manager) {
	t.Helper()

	db := testkit.NewIsolatedSchema(t, tables...).Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	txm := driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper(),
	)
	return &store{tracer: observability.NewMockInfraLayerTracer(t), db: db}, txm
}

// claimInTx は、1 つの tx で claim し、Claim の結果をそのまま返します。
func claimInTx(ctx context.Context, t *testing.T, s *store, txm tx.Manager, p idempotencybndry.ClaimParams) (bool, error) {
	t.Helper()

	var claimed bool
	var claimErr error
	err := txm.Do(ctx, func(ctx context.Context) error {
		claimed, claimErr = s.Claim(ctx, p)
		return claimErr
	})
	if claimErr == nil {
		require.NoError(t, err)
	} else {
		require.Error(t, err)
	}
	return claimed, claimErr
}

func requireUndefinedTable(t *testing.T, err error) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorIs(t, err, apperror.ErrInternal)
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "42P01", pgErr.Code)
}

func newClaimParams(scope string, fingerprint []byte) idempotencybndry.ClaimParams {
	return idempotencybndry.ClaimParams{
		Scope: scope, Key: "key-1", Method: "POST", Path: "/v1/users",
		Fingerprint: fingerprint, ExpiresAt: time.Date(2999, time.January, 2, 3, 4, 5, 678901000, time.UTC),
	}
}

func insertKey(ctx context.Context, db driver.DatabaseDriver, p idempotencybndry.ClaimParams) error {
	q := query.Use(driver.Gorm(ctx, db))
	return q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.insert_key")).
		Omit(q.IdempotencyKey.ID, q.IdempotencyKey.CreatedAt).
		Create(&model.IdempotencyKey{
			Scope: p.Scope, IdempotencyKey: p.Key, RequestMethod: p.Method, RequestPath: p.Path,
			RequestFingerprint: p.Fingerprint, Status: "claimed", ExpiresAt: p.ExpiresAt,
		})
}

func readKey(ctx context.Context, t *testing.T, db driver.DatabaseDriver, scope, key string) *model.IdempotencyKey {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.take_key")).
		Where(q.IdempotencyKey.Scope.Eq(scope), q.IdempotencyKey.IdempotencyKey.Eq(key)).
		Take()
	require.NoError(t, err)
	return row
}

func countKeys(ctx context.Context, t *testing.T, db driver.DatabaseDriver, scope string) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	n, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.count_keys")).
		Where(q.IdempotencyKey.Scope.Eq(scope)).
		Count()
	require.NoError(t, err)
	return n
}

func deleteKeysAfterTest(t *testing.T, db driver.DatabaseDriver, scope string) {
	t.Helper()

	t.Cleanup(func() {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, db))
		_, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.delete_keys")).
			Where(q.IdempotencyKey.Scope.Eq(scope)).
			Delete()
		require.NoError(t, err)
	})
}

func readSession(ctx context.Context, db driver.DatabaseDriver) (session, error) {
	var v session
	err := driver.Gorm(driver.WithQueryName(ctx, "test.read_session"), db).Raw(readSessionSQL).Scan(&v).Error
	return v, err
}

func newFingerprint(b byte) []byte {
	fp := make([]byte, 32)
	for i := range fp {
		fp[i] = b
	}
	return fp
}

// newOversizedScope は、(scope, idempotency_key) の一意インデックスに載せられない長さの scope を返します。
// btree のインデックス行は 8191 バイトが上限で、超えると SQLSTATE 54000 になります。
// 中身を 16 進で散らすのは、同じ文字の繰り返しだと圧縮が効いて上限に届かないためです。
func newOversizedScope() string {
	var sb strings.Builder
	for i := range 200 {
		sum := sha256.Sum256([]byte{byte(i), byte(i >> 8)})
		sb.WriteString(hex.EncodeToString(sum[:]))
	}
	return sb.String()
}

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &store{
		tracer: tf.Infra(),
		db:     testDB,
	}

	assert.Equal(t, expected, New(testDB, tf))
}

func Test_store_Claim(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	s := &store{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新規キーのclaimはtrueを返しclaimed状態の行を作成する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-claim-new", "key-1"
				fp := newFingerprint(0xAB)

				claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: fp, ExpiresAt: time.Now().Add(24 * time.Hour),
				})
				require.NoError(t, err)
				assert.True(t, claimed)

				rec, err := s.Get(ctx, scope, key)
				require.NoError(t, err)
				require.NotNil(t, rec)
				assert.Equal(t, idempotencybndry.StatusClaimed, rec.Status)
				assert.Nil(t, rec.ResponseStatus)
				assert.Equal(t, fp, rec.Fingerprint)
			})
		})

		t.Run("同一キーの再claimはfalseを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-claim-again", "key-1"
				params := idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: newFingerprint(0xAC), ExpiresAt: time.Now().Add(24 * time.Hour),
				}

				claimed, err := s.Claim(ctx, params)
				require.NoError(t, err)
				require.True(t, claimed)

				again, err := s.Claim(ctx, params)
				require.NoError(t, err)
				assert.False(t, again)
			})
		})

		t.Run("渡した値と DB の既定値で行を作る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				p := newClaimParams("test-scope-claim-row", newFingerprint(0xB1))
				claimed, err := s.Claim(ctx, p)
				require.NoError(t, err)
				require.True(t, claimed)

				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				got := readKey(ctx, t, testDB, p.Scope, "key-1")
				assert.False(t, got.ID.IsNil())
				assert.True(t, got.CreatedAt.Equal(now))
				assert.True(t, got.ExpiresAt.Equal(p.ExpiresAt))
				assert.Equal(t, &model.IdempotencyKey{
					ID: got.ID, Scope: p.Scope, IdempotencyKey: "key-1",
					RequestMethod: "POST", RequestPath: "/v1/users", RequestFingerprint: p.Fingerprint,
					Status: "claimed", CreatedAt: got.CreatedAt, ExpiresAt: got.ExpiresAt,
				}, got)
				columns, err := testkit.ColumnNames(ctx, testDB, model.TableNameIdempotencyKey)
				require.NoError(t, err)
				assert.ElementsMatch(t, []string{
					"id", "scope", "idempotency_key", "request_method", "request_path", "request_fingerprint", "status",
					"response_status", "response_payload", "created_at", "completed_at", "expires_at",
				}, columns)
			})
		})

		t.Run("既存キーなら指紋が違っても元の行を変えず、lock_timeout を戻す", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			err := o.txm.Do(context.Background(), func(ctx context.Context) error {
				first := newClaimParams("test-scope-claim-fingerprint", newFingerprint(0xB2))
				claimed, err := o.Claim(ctx, first)
				require.NoError(t, err)
				require.True(t, claimed)
				before := readKey(ctx, t, o.db, first.Scope, "key-1")
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.reset_lock_timeout"), o.db).Exec(resetLockTimeoutSQL).Error)
				reset, err := readSession(ctx, o.db)
				require.NoError(t, err)

				o.queries = nil
				claimed, err = o.Claim(ctx, newClaimParams(first.Scope, newFingerprint(0xB3)))
				require.NoError(t, err)
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "SetClaimLockTimeout", Status: "success"},
					{Name: "ClaimIdempotencyKey", Status: "success"},
					{Name: "ResetClaimLockTimeout", Status: "success"},
				}, o.queries)
				assert.False(t, claimed)
				assert.Equal(t, before, readKey(ctx, t, o.db, first.Scope, "key-1"))
				restored, err := readSession(ctx, o.db)
				require.NoError(t, err)
				assert.Equal(t, reset, restored)
				return errSubjectRollback
			})
			require.ErrorIs(t, err, errSubjectRollback)
		})

		t.Run("待ち時間の上限を 3 秒に設定する", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			isolated, txm := newIsolatedStore(t, "idempotency_keys")
			initial, err := readSession(ctx, isolated.db)
			require.NoError(t, err)
			require.NotEqual(t, "3s", initial.LockTimeout)
			_, err = isolated.db.Exec(ctx, "ALTER TABLE idempotency_keys ADD CHECK (current_setting('lock_timeout') = '3s')")
			require.NoError(t, err)

			claimed, err := claimInTx(ctx, t, isolated, txm, newClaimParams("test-scope-claim-timeout", newFingerprint(0xB6)))

			require.NoError(t, err)
			assert.True(t, claimed)
		})

		t.Run("先の claim が確定すると、待っていた claim は false を返し、保存済みの結果を変えない", func(t *testing.T) {
			t.Parallel()

			first := newClaimParams("test-scope-claim-after-commit", newFingerprint(0xC1))
			claimed, rec := claimWhileHeld(t, s, first, newFingerprint(0xC2), nil)
			assert.False(t, claimed)
			assert.Equal(t, &idempotencybndry.Record{
				Status: idempotencybndry.StatusCompleted, ResponseStatus: new(int32(201)),
				ResponsePayload: []byte("first"), Fingerprint: first.Fingerprint,
			}, rec)
		})

		t.Run("先の claim が取り消されると、待っていた claim は true を返す", func(t *testing.T) {
			t.Parallel()

			first := newClaimParams("test-scope-claim-after-rollback", newFingerprint(0xC3))
			claimed, rec := claimWhileHeld(t, s, first, newFingerprint(0xC4), errHolderRollback)
			assert.True(t, claimed)
			assert.Equal(t, &idempotencybndry.Record{
				Status: idempotencybndry.StatusClaimed, Fingerprint: newFingerprint(0xC4),
			}, rec)
		})

		t.Run("ほかの書き込みと同じ tx で確定し、一緒に取り消される", func(t *testing.T) {
			t.Parallel()

			assertClaimedWithOtherWrites(t, s)
		})

		t.Run("claim を確定した後、同じ接続の次の tx に claim の待ち時間が残らない", func(t *testing.T) {
			t.Parallel()

			assertClaimLockTimeoutNotCarriedOver(t)
		})

		t.Run("claim後の業務クエリは復元済みlock_timeoutで動き3s超のロック待ちでも55P03にならない", func(t *testing.T) {
			t.Parallel()

			assertClaimLockTimeoutRestored(t, s)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロック競合タイムアウト時はErrLockTimeoutを返す", func(t *testing.T) {
			t.Parallel()

			assertClaimLockContentionTimeout(t, s, testDB)
		})

		t.Run("claim挿入が汎用DBエラーで失敗した場合はErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 一意インデックスに載らない長さの scope は、ロック競合でも既存行でもなく、値の不正
				// としても分類されない記憶域の上限（SQLSTATE 54000）で失敗し、ErrInternal へ正規化される。
				params := idempotencybndry.ClaimParams{
					Scope: newOversizedScope(), Key: "key-1", Method: "POST", Path: "/v1/users",
					Fingerprint: newFingerprint(0x05), ExpiresAt: time.Now().Add(time.Hour),
				}
				_, err := s.Claim(ctx, params)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("一意制約でない制約の違反は、既存キーにせずエラーにし、lock_timeout を戻す文を送らない", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			err := o.txm.Do(context.Background(), func(ctx context.Context) error {
				claimed, err := o.Claim(ctx, newClaimParams("test-scope-claim-null", nil))
				assert.False(t, claimed)
				return err
			})
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, []testkit.ObservedQuery{
				{Name: "SetClaimLockTimeout", Status: "success"},
				{Name: "ClaimIdempotencyKey", Status: "error", ErrorClass: "constraint"},
			}, o.queries)
		})

		t.Run("lock_timeout を設定できなければ、行を作る文を送らない", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			err := o.txm.Do(context.Background(), func(ctx context.Context) error {
				var pgErr *pgconn.PgError
				require.ErrorAs(t, insertKey(ctx, o.db, newClaimParams("test-scope-claim-aborted", nil)), &pgErr)
				require.Equal(t, "23502", pgErr.Code)
				o.queries = nil
				claimed, err := o.Claim(ctx, newClaimParams("test-scope-claim-aborted", newFingerprint(0xB4)))
				assert.False(t, claimed)
				return err
			})
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Equal(t, []testkit.ObservedQuery{
				{Name: "SetClaimLockTimeout", Status: "error", ErrorClass: "unknown"},
			}, o.queries)
		})

		t.Run("行を作った後に lock_timeout を戻せなければ、作れたことにせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			o := newObservedStore(t)
			o.after = func(name string) {
				if name == "ClaimIdempotencyKey" {
					cancel()
				}
			}
			var claimed bool
			var claimErr error
			err := o.txm.Do(ctx, func(ctx context.Context) error {
				claimed, claimErr = o.Claim(ctx, newClaimParams("test-scope-claim-reset", newFingerprint(0xB5)))
				return claimErr
			})
			require.Error(t, err)
			require.ErrorIs(t, claimErr, apperror.ErrCanceled)
			assert.False(t, claimed)
		})

		t.Run("主キーの違反は、既存キーにせず、競合として返す", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			isolated, txm := newIsolatedStore(t, "idempotency_keys")
			require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.fix_key_id"), isolated.db).Exec(fixKeyIDSQL).Error)
			claimed, err := claimInTx(ctx, t, isolated, txm, newClaimParams("test-scope-claim-first-id", newFingerprint(0xD1)))
			require.NoError(t, err)
			require.True(t, claimed)

			claimed, err = claimInTx(ctx, t, isolated, txm, newClaimParams("test-scope-claim-same-id", newFingerprint(0xD2)))
			assert.False(t, claimed)
			var pgErr *pgconn.PgError
			require.ErrorIs(t, err, apperror.ErrConflict)
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "23505", pgErr.Code)
			assert.Equal(t, "idempotency_keys_id_primary", pgErr.ConstraintName)
			q := query.Use(driver.Gorm(ctx, isolated.db))
			rows, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.find_keys")).Find()
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, "test-scope-claim-first-id", rows[0].Scope)
		})

		t.Run("トランザクションの外では、行を作らずに内部エラーを返す", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			claimed, err := o.Claim(t.Context(), newClaimParams("test-scope-claim-outside", newFingerprint(0xD4)))
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.False(t, claimed)
			assert.Empty(t, o.queries)
		})

		t.Run("DB のエラーは、既存キーにせず、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			isolated, txm := newIsolatedStore(t)
			claimed, err := claimInTx(t.Context(), t, isolated, txm, newClaimParams("test-scope-claim-undefined-table", newFingerprint(0xD3)))
			assert.False(t, claimed)
			requireUndefinedTable(t, err)
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := s.Claim(ctx, idempotencybndry.ClaimParams{
				Scope: "ctx-cancel", Key: "key-1", Method: "POST", Path: "/v1/users",
				Fingerprint: newFingerprint(0x03), ExpiresAt: time.Now().Add(time.Hour),
			})
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func assertClaimLockTimeoutNotCarriedOver(t *testing.T) {
	t.Helper()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	var sent []string
	db := testkit.NewIsolatedSchema(t, "idempotency_keys").Open(t, logging.NewTestLogger(t),
		func(r testkit.StatementRecord) { sent = append(sent, r.Name) },
		func(in *config.Loader) { in.DBConnection.MaxConns, in.DBConnection.MinConns = 1, 0 })
	s := &store{tracer: observability.NewMockInfraLayerTracer(t), db: db}
	var lent []*sql.Conn
	lender := mock_driver.NewMockDatabaseDriver(gomock.NewController(t))
	lender.EXPECT().Conn(gomock.Any()).DoAndReturn(func(ctx context.Context) (*sql.Conn, error) {
		conn, err := db.Conn(ctx)
		if conn != nil {
			lent = append(lent, conn)
		}
		return conn, err
	}).AnyTimes()
	// 返し忘れた接続が残ると、db を閉じる所で止まる。
	t.Cleanup(func() {
		for _, conn := range lent {
			_ = conn.Close()
		}
	})
	txm := driver.NewTransactionManager(lender, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var before, after session
	require.NoError(t, txm.Do(ctx, func(ctx context.Context) error {
		var err error
		if before, err = readSession(ctx, db); err != nil {
			return err
		}
		claimed, err := s.Claim(ctx, newClaimParams("test-scope-claim-carried-over", newFingerprint(0xD1)))
		assert.True(t, claimed)
		return err
	}))
	require.NoError(t, txm.Do(ctx, func(ctx context.Context) error {
		var err error
		after, err = readSession(ctx, db)
		return err
	}))

	assert.Subset(t, sent, []string{"SetClaimLockTimeout", "ClaimIdempotencyKey", "ResetClaimLockTimeout"})
	assert.NotEqual(t, claimLockTimeout.String(), before.LockTimeout)
	assert.Equal(t, before, after)
	assert.Zero(t, db.Stats().AcquiredConns())
}

// 保持側の tx が終わるまで INSERT を待たせるため、保持側と同じキーを挿入します。
func assertClaimLockTimeoutRestored(t *testing.T, s *store) {
	t.Helper()

	// 再試行すると、待つ側の goroutine と、その終わりを知らせるチャネルを、2 度使ってしまう。
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t, func(l *config.Loader) { l.Database.TxMaxRetries = 1 }))
	txm := driver.NewTransactionManager(s.db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	held := newClaimParams("test-scope-lock-timeout-held", newFingerprint(0x06))
	pid, ended := make(chan int, 1), make(chan struct{})
	var subjectErr, insertErr error
	subject := func() {
		defer close(ended)
		subjectErr = txm.Do(base, func(ctx context.Context) error {
			claimed, err := s.Claim(ctx, newClaimParams("test-scope-lock-timeout-restored", newFingerprint(0x07)))
			if err != nil {
				return err
			}
			if !claimed {
				return xerrors.New("subject: expected fresh claim to succeed")
			}
			if err := testkit.SendBackendPID(ctx, s.db, pid); err != nil {
				return err
			}
			insertErr = insertKey(ctx, s.db, held)
			return errSubjectRollback
		})
	}

	started := false
	holderErr := txm.Do(base, func(ctx context.Context) error {
		if err := insertKey(ctx, s.db, held); err != nil {
			return err
		}
		started = true
		go subject()
		if err := testkit.WaitUntilBlocked(ctx, s.db, pid, ended); err != nil {
			return err
		}
		time.Sleep(claimLockTimeout + time.Second)
		return errHolderRollback
	})
	if started {
		<-ended
	}
	require.ErrorIs(t, holderErr, errHolderRollback)
	require.NoError(t, insertErr)
	require.ErrorIs(t, subjectErr, errSubjectRollback)
}

// assertClaimLockContentionTimeout は、同一 (scope,key) を claim する 2 本の業務 tx を
// 並行競合させ、競合側が 55P03 → ErrLockTimeout へ正規化されることを検証するテストヘルパーです。
// testkit の WithinTx は txLock で直列化するため再現できないので、TransactionManager を
// 2 本（= 2 コネクション）並行で走らせて再現します。
func assertClaimLockContentionTimeout(t *testing.T, s *store, testDB driver.DatabaseDriver) {
	t.Helper()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

	params := idempotencybndry.ClaimParams{
		Scope: "lock-timeout-scope", Key: "key-1", Method: "POST", Path: "/v1/users",
		Fingerprint: newFingerprint(0x04), ExpiresAt: time.Now().Add(time.Hour),
	}

	holderClaimed := make(chan struct{})
	releaseHolder := make(chan struct{})
	holderDone := make(chan error, 1)

	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseHolder) }) }
	t.Cleanup(release) // 失敗時も保持側 goroutine をリークさせない

	// 保持側 tx: 同一キーを claim し、競合側がタイムアウトするまで未コミットで保持する。
	go func() {
		holderDone <- txm.Do(context.Background(), func(ctx context.Context) error {
			claimed, err := s.Claim(ctx, params)
			if err != nil {
				return err
			}
			if !claimed {
				return xerrors.New("holder: expected fresh claim to succeed")
			}
			close(holderClaimed)
			<-releaseHolder
			// 行を残さないようエラー返却で rollback させる。
			return errHolderRollback
		})
	}()

	// 保持側が claim 済み（行ロック確立）になるまで待つ。失敗時は holderDone で検知。
	select {
	case <-holderClaimed:
	case err := <-holderDone:
		require.NoError(t, err, "保持側 tx が claim 前に失敗した")
		return
	}

	// 接続の既定の上限を期限より長くし、Claim が自分の上限を設定しなければ期限切れになるようにする。
	// 接続を 1 本にして、時間切れの後に同じ接続を使う次の利用者へ、その上限が残らないことも見る。
	contender := newObservedStore(t, func(l *config.Loader) {
		l.DBConnection.MaxConns = 1
		l.Database.LockTimeout = time.Minute
	})
	before, err := readSession(context.Background(), contender.db)
	require.NoError(t, err)
	contender.queries = nil
	contenderCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	contenderErr := contender.txm.Do(contenderCtx, func(ctx context.Context) error {
		_, err := contender.Claim(ctx, params)
		return err
	})
	require.ErrorIs(t, contenderErr, idempotencybndry.ErrLockTimeout)
	assert.Equal(t, []testkit.ObservedQuery{
		{Name: "SetClaimLockTimeout", Status: "success"},
		{Name: "ClaimIdempotencyKey", Status: "error", ErrorClass: "timeout"},
	}, contender.queries)
	after, err := readSession(context.Background(), contender.db)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	release()
	require.ErrorIs(t, <-holderDone, errHolderRollback)
}

// claimWhileHeld は、first を claim して完了した tx を、同じキーの claim が待ち始めるまで保ってから outcome で終えます。
func claimWhileHeld(
	t *testing.T, s *store, first idempotencybndry.ClaimParams, waiterFingerprint []byte, outcome error,
) (bool, *idempotencybndry.Record) {
	t.Helper()

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(s.db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	deleteKeysAfterTest(t, s.db, first.Scope)
	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	second := first
	second.Fingerprint = waiterFingerprint
	pid, ended := make(chan int, 1), make(chan struct{})
	var (
		claimed   bool
		rec       *idempotencybndry.Record
		waiterErr error
	)
	waiter := func() {
		defer close(ended)
		waiterErr = txm.Do(base, func(ctx context.Context) error {
			if err := testkit.SendBackendPID(ctx, s.db, pid); err != nil {
				return err
			}
			var err error
			if claimed, err = s.Claim(ctx, second); err != nil {
				return err
			}
			rec, err = s.Get(ctx, second.Scope, second.Key)
			return err
		})
	}

	started := false
	holderErr := txm.Do(base, func(ctx context.Context) error {
		if _, err := s.Claim(ctx, first); err != nil {
			return err
		}
		if err := s.Complete(ctx, idempotencybndry.CompleteParams{
			Scope: first.Scope, Key: first.Key, ResponseStatus: 201, ResponsePayload: []byte("first"),
		}); err != nil {
			return err
		}
		started = true
		go waiter()
		if err := testkit.WaitUntilBlocked(ctx, s.db, pid, ended); err != nil {
			return err
		}
		return outcome
	})
	if started {
		<-ended
	}
	require.ErrorIs(t, holderErr, outcome)
	require.NoError(t, waiterErr)
	return claimed, rec
}

// savepoint の中で書いた行の xmin は、tx の番号と一致しません。Complete は冪等性キーの行の xmin を
// 置き換えるため、Claim の分は Complete の前に数えます。
func assertClaimedWithOtherWrites(t *testing.T, s *store) {
	t.Helper()

	const id = "test-scope-claim-with-other-writes"
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(s.db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	deleteKeysAfterTest(t, s.db, id)
	t.Cleanup(func() {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, s.db))
		_, err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "test.delete_streams")).
			Where(q.RealtimeStreamSequence.StreamID.Eq(id)).
			Delete()
		require.NoError(t, err)
	})
	write := func(outcome error) error {
		return txm.Do(context.Background(), func(ctx context.Context) error {
			_, err := s.Claim(ctx, newClaimParams(id, newFingerprint(0xB6)))
			require.NoError(t, err)
			q := query.Use(driver.Gorm(ctx, s.db))
			require.NoError(t, q.RealtimeStreamSequence.
				WithContext(driver.WithQueryName(ctx, "test.insert_stream")).
				Create(&model.RealtimeStreamSequence{StreamID: id, LastSequence: 1}))
			var ownRows int
			require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.count_own_rows"), s.db).Raw(countOwnRowsSQL, id).Scan(&ownRows).Error)
			assert.Equal(t, 2, ownRows)
			require.NoError(t, s.Complete(ctx, idempotencybndry.CompleteParams{Scope: id, Key: "key-1", ResponseStatus: 201}))
			require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.count_own_rows"), s.db).Raw(countOwnRowsSQL, id).Scan(&ownRows).Error)
			assert.Equal(t, 2, ownRows)
			return outcome
		})
	}
	count := func() (int64, int64) {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, s.db))
		streams, err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "test.count_streams")).
			Where(q.RealtimeStreamSequence.StreamID.Eq(id)).
			Count()
		require.NoError(t, err)
		return countKeys(ctx, t, s.db, id), streams
	}

	require.ErrorIs(t, write(errSubjectRollback), errSubjectRollback)
	keys, streams := count()
	assert.Zero(t, keys)
	assert.Zero(t, streams)

	require.NoError(t, write(nil))
	keys, streams = count()
	assert.Equal(t, int64(1), keys)
	assert.Equal(t, int64(1), streams)
}

func Test_store_Get(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	s := &store{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未claimのキーはnilを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Claim(ctx, newClaimParams("test-scope-get-other", newFingerprint(0xD4)))
				require.NoError(t, err)

				rec, err := s.Get(ctx, "test-scope-get-missing", "key-1")
				require.NoError(t, err)
				assert.Nil(t, rec)
			})
		})

		t.Run("同じ scope の別のキーとは区別する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first := newClaimParams("test-scope-get-keys", newFingerprint(0xC5))
				second := first
				second.Key, second.Fingerprint = "key-2", newFingerprint(0xC6)
				for _, p := range []idempotencybndry.ClaimParams{first, second} {
					_, err := s.Claim(ctx, p)
					require.NoError(t, err)
				}

				rec, err := s.Get(ctx, second.Scope, second.Key)
				require.NoError(t, err)
				require.NotNil(t, rec)
				assert.Equal(t, second.Fingerprint, rec.Fingerprint)
				rec, err = s.Get(ctx, second.Scope, "key-3")
				require.NoError(t, err)
				assert.Nil(t, rec)
			})
		})

		t.Run("1 つの文を決まった名前で送り、行が無くても成功として計測に残す", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			require.NoError(t, o.txm.Do(context.Background(), func(ctx context.Context) error {
				_, err := o.Get(ctx, "test-scope-observed", "key-1")
				return err
			}))
			assert.Equal(t, []testkit.ObservedQuery{{Name: "GetIdempotencyKey", Status: "success"}}, o.queries)
		})

		t.Run("claim済みのキーはclaimed状態で結果未保存の記録を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-get-claimed", "key-1"
				fp := newFingerprint(0xAD)

				claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: fp, ExpiresAt: time.Now().Add(24 * time.Hour),
				})
				require.NoError(t, err)
				require.True(t, claimed)

				rec, err := s.Get(ctx, scope, key)
				require.NoError(t, err)
				require.NotNil(t, rec)
				assert.Equal(t, idempotencybndry.StatusClaimed, rec.Status)
				assert.Nil(t, rec.ResponseStatus)
				assert.Equal(t, fp, rec.Fingerprint)
			})
		})

		t.Run("complete済みのキーはcompleted状態と保存結果を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-get-completed", "key-1"

				claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: newFingerprint(0xAE), ExpiresAt: time.Now().Add(24 * time.Hour),
				})
				require.NoError(t, err)
				require.True(t, claimed)

				payload := []byte(`{"v":1}`)
				require.NoError(t, s.Complete(ctx, idempotencybndry.CompleteParams{
					Scope: scope, Key: key, ResponseStatus: 201, ResponsePayload: payload,
				}))

				done, err := s.Get(ctx, scope, key)
				require.NoError(t, err)
				require.NotNil(t, done)
				assert.Equal(t, idempotencybndry.StatusCompleted, done.Status)
				require.NotNil(t, done.ResponseStatus)
				assert.Equal(t, int32(201), *done.ResponseStatus)
				assert.Equal(t, payload, done.ResponsePayload)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB のエラーは、存在しない扱いにせず、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			isolated, _ := newIsolatedStore(t)
			rec, err := isolated.Get(t.Context(), "test-scope-get-undefined-table", "key-1")
			assert.Nil(t, rec)
			requireUndefinedTable(t, err)
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := s.Get(ctx, "ctx-cancel", "key-1")
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_store_Complete(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	s := &store{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("claim済みキーのcompleteでcompleted状態と結果が保存される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-complete", "key-1"

				claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: newFingerprint(0xAF), ExpiresAt: time.Now().Add(24 * time.Hour),
				})
				require.NoError(t, err)
				require.True(t, claimed)

				payload := []byte(`{"v":1}`)
				require.NoError(t, s.Complete(ctx, idempotencybndry.CompleteParams{
					Scope: scope, Key: key, ResponseStatus: 201, ResponsePayload: payload,
				}))

				done, err := s.Get(ctx, scope, key)
				require.NoError(t, err)
				require.NotNil(t, done)
				assert.Equal(t, idempotencybndry.StatusCompleted, done.Status)
				require.NotNil(t, done.ResponseStatus)
				assert.Equal(t, int32(201), *done.ResponseStatus)
				assert.Equal(t, payload, done.ResponsePayload)
			})
		})

		t.Run("別の scope の同じキーと、同じ scope の別のキーには触れない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const mine, other = "test-scope-complete-mine", "test-scope-complete-other"
				for _, scope := range []string{mine, other} {
					_, err := s.Claim(ctx, newClaimParams(scope, newFingerprint(0xB7)))
					require.NoError(t, err)
				}
				sibling := newClaimParams(mine, newFingerprint(0xC7))
				sibling.Key = "key-2"
				_, err := s.Claim(ctx, sibling)
				require.NoError(t, err)
				before, siblingBefore := readKey(ctx, t, testDB, other, "key-1"), readKey(ctx, t, testDB, mine, "key-2")

				require.NoError(t, s.Complete(ctx, idempotencybndry.CompleteParams{
					Scope: mine, Key: "key-1", ResponseStatus: 201, ResponsePayload: []byte(`{}`),
				}))

				assert.Equal(t, "completed", readKey(ctx, t, testDB, mine, "key-1").Status)
				assert.Equal(t, before, readKey(ctx, t, testDB, other, "key-1"))
				assert.Equal(t, siblingBefore, readKey(ctx, t, testDB, mine, "key-2"))
				rec, err := s.Get(ctx, other, "key-1")
				require.NoError(t, err)
				require.NotNil(t, rec)
				assert.Equal(t, idempotencybndry.StatusClaimed, rec.Status)
			})
		})

		t.Run("本文の nil は NULL として保存し、nil で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				stored, payload := completeWith(ctx, t, s, "test-scope-complete-nil", nil)
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				assert.Nil(t, stored.ResponsePayload)
				require.NotNil(t, stored.CompletedAt)
				assert.True(t, stored.CompletedAt.Equal(now))
				assert.Nil(t, payload)
			})
		})

		t.Run("長さ 0 の本文は空の値として保存し、nil でない空で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				stored, payload := completeWith(ctx, t, s, "test-scope-complete-empty", []byte{})
				assert.Equal(t, new([]byte{}), stored.ResponsePayload)
				assert.Equal(t, []byte{}, payload)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			err := o.txm.Do(context.Background(), func(ctx context.Context) error {
				_, err := o.Claim(ctx, newClaimParams("test-scope-observed", newFingerprint(0xC8)))
				require.NoError(t, err)
				o.queries = nil
				require.NoError(t, o.Complete(ctx, idempotencybndry.CompleteParams{Scope: "test-scope-observed", Key: "key-1"}))
				return errSubjectRollback
			})
			require.ErrorIs(t, err, errSubjectRollback)
			assert.Equal(t, []testkit.ObservedQuery{{Name: "CompleteIdempotencyKey", Status: "success"}}, o.queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完了したキーへの再度のcompleteはエラーになり、保存した結果を変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope = "test-scope-complete-twice"
				before, _ := completeWith(ctx, t, s, scope, []byte(`{"v":1}`))

				err := s.Complete(ctx, idempotencybndry.CompleteParams{
					Scope: scope, Key: "key-1", ResponseStatus: 500, ResponsePayload: []byte(`{"v":2,"w":3}`),
				})
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Equal(t, before, readKey(ctx, t, testDB, scope, "key-1"))
			})
		})

		t.Run("存在しないキーへのcompleteはエラーになり、scope かキーだけが同じ行を変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				sameScope := newClaimParams("missing-scope", newFingerprint(0xD5))
				sameKey := newClaimParams("test-scope-complete-missing-other", newFingerprint(0xD6))
				sameKey.Key = "missing-key"
				for _, p := range []idempotencybndry.ClaimParams{sameScope, sameKey} {
					_, err := s.Claim(ctx, p)
					require.NoError(t, err)
				}
				scopeBefore := readKey(ctx, t, testDB, sameScope.Scope, sameScope.Key)
				keyBefore := readKey(ctx, t, testDB, sameKey.Scope, sameKey.Key)

				err := s.Complete(ctx, idempotencybndry.CompleteParams{
					Scope: "missing-scope", Key: "missing-key",
					ResponseStatus: 201, ResponsePayload: []byte(`{}`),
				})
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Equal(t, scopeBefore, readKey(ctx, t, testDB, sameScope.Scope, sameScope.Key))
				assert.Equal(t, keyBefore, readKey(ctx, t, testDB, sameKey.Scope, sameKey.Key))
			})
		})

		t.Run("DB のエラーは、内部エラーとして返す", func(t *testing.T) {
			t.Parallel()

			isolated, _ := newIsolatedStore(t)
			requireUndefinedTable(t, isolated.Complete(t.Context(), idempotencybndry.CompleteParams{
				Scope: "test-scope-complete-undefined-table", Key: "key-1", ResponseStatus: 201, ResponsePayload: []byte("{}"),
			}))
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := s.Complete(ctx, idempotencybndry.CompleteParams{
				Scope: "ctx-cancel", Key: "key-1", ResponseStatus: 201, ResponsePayload: []byte(`{}`),
			})
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func completeWith(ctx context.Context, t *testing.T, s *store, scope string, payload []byte) (*model.IdempotencyKey, []byte) {
	t.Helper()

	_, err := s.Claim(ctx, newClaimParams(scope, newFingerprint(0xB8)))
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, idempotencybndry.CompleteParams{
		Scope: scope, Key: "key-1", ResponseStatus: 201, ResponsePayload: payload,
	}))
	rec, err := s.Get(ctx, scope, "key-1")
	require.NoError(t, err)
	require.NotNil(t, rec)
	return readKey(ctx, t, s.db, scope, "key-1"), rec.ResponsePayload
}

func Test_store_DeleteExpired(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	s := &store{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cutoffより古い失効行を削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-gc", "key-1"

				claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: newFingerprint(0x01), ExpiresAt: time.Now().Add(-1 * time.Hour),
				})
				require.NoError(t, err)
				require.True(t, claimed)

				deleted, err := s.DeleteExpired(ctx, time.Now(), 100)
				require.NoError(t, err)
				// DeleteExpired は scope 非限定でテーブル全体を対象とするため、共有DB上では他の失効行も
				// 含まれ得る。厳密件数に依存せず「1件以上削除された」ことのみ検証し、対象行の削除は
				// 後続の Get==nil で担保する。
				assert.GreaterOrEqual(t, deleted, int64(1))

				rec, err := s.Get(ctx, scope, key)
				require.NoError(t, err)
				assert.Nil(t, rec)
			})
		})

		t.Run("失効行が無ければ0件", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope, key = "test-scope-gc-fresh", "key-1"

				claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
					Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
					Fingerprint: newFingerprint(0x02), ExpiresAt: time.Now().Add(24 * time.Hour),
				})
				require.NoError(t, err)
				require.True(t, claimed)

				deleted, err := s.DeleteExpired(ctx, time.Now().Add(-48*time.Hour), 100)
				require.NoError(t, err)
				assert.Equal(t, int64(0), deleted)
			})
		})

		t.Run("失効行がlimitを超える場合はlimit件で頭打ちになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				const scope = "test-scope-gc-limit"
				keys := []string{"key-1", "key-2", "key-3"}

				for i, key := range keys {
					claimed, err := s.Claim(ctx, idempotencybndry.ClaimParams{
						Scope: scope, Key: key, Method: "POST", Path: "/v1/users",
						Fingerprint: newFingerprint(byte(0x10 + i)), ExpiresAt: time.Now().Add(-1 * time.Hour),
					})
					require.NoError(t, err)
					require.True(t, claimed)
				}

				deleted, err := s.DeleteExpired(ctx, time.Now(), 2)
				require.NoError(t, err)
				assert.Equal(t, int64(2), deleted)

				// 削除順は expires_at 昇順で共有DB上の他の失効行が先に消え得るため、
				// 「3 件作成し 2 件しか消えない以上、この scope に 1 件以上残る」ことで頭打ちを検証する。
				remaining := 0
				for _, key := range keys {
					rec, err := s.Get(ctx, scope, key)
					require.NoError(t, err)
					if rec != nil {
						remaining++
					}
				}
				assert.GreaterOrEqual(t, remaining, 1)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			o := newObservedStore(t)
			err := o.txm.Do(context.Background(), func(ctx context.Context) error {
				deleted, err := o.DeleteExpired(ctx, time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC), 1)
				require.NoError(t, err)
				assert.Zero(t, deleted)
				return errSubjectRollback
			})
			require.ErrorIs(t, err, errSubjectRollback)
			assert.Equal(t, []testkit.ObservedQuery{{Name: "DeleteExpiredIdempotencyKeys", Status: "success"}}, o.queries)
		})

		t.Run("完了したかによらず、期限の古い順に上限まで削除し、期限が cutoff と同じ行は残す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 共有DB上のほかの行より古い時刻だけを対象にする。
				cutoff := time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)
				const oldest, older, same = "test-scope-gc-oldest", "test-scope-gc-older", "test-scope-gc-same"
				insertExpiring(ctx, t, s, older, cutoff.Add(-time.Hour))
				insertExpiring(ctx, t, s, oldest, cutoff.Add(-2*time.Hour))
				insertExpiring(ctx, t, s, same, cutoff)
				require.NoError(t, s.Complete(ctx, idempotencybndry.CompleteParams{Scope: oldest, Key: "key-1", ResponseStatus: 201}))

				assertDeletes(ctx, t, s, cutoff, 0, 0, oldest, older, same)
				assertDeletes(ctx, t, s, cutoff, 1, 1, older, same)
				assertDeletes(ctx, t, s, cutoff, 100, 1, same)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負の上限は、期限切れの行を残してエラーになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				cutoff := time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)
				insertExpiring(ctx, t, s, "test-scope-gc-negative", cutoff.Add(-time.Hour))

				deleted, err := s.DeleteExpired(ctx, cutoff, -1)
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Zero(t, deleted)
				assertDeletes(ctx, t, s, cutoff, 0, 0, "test-scope-gc-negative")
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := s.DeleteExpired(ctx, time.Now(), 100)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func insertExpiring(ctx context.Context, t *testing.T, s *store, scope string, expiresAt time.Time) {
	t.Helper()

	p := newClaimParams(scope, newFingerprint(0xB9))
	p.ExpiresAt = expiresAt
	claimed, err := s.Claim(ctx, p)
	require.NoError(t, err)
	require.True(t, claimed)
}

// assertDeletes は、limit 件までの削除が want 件を消し、この試験の行のうち remaining だけが残ることを確かめます。
func assertDeletes(
	ctx context.Context, t *testing.T, s *store, cutoff time.Time, limit int32, want int64, remaining ...string,
) {
	t.Helper()

	deleted, err := s.DeleteExpired(ctx, cutoff, limit)
	require.NoError(t, err)
	assert.Equal(t, want, deleted)

	q := query.Use(driver.Gorm(ctx, s.db))
	rows, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.find_expired_keys")).
		Where(q.IdempotencyKey.ExpiresAt.Lte(cutoff)).
		Order(q.IdempotencyKey.ExpiresAt).
		Find()
	require.NoError(t, err)
	scopes := make([]string, len(rows))
	for i, row := range rows {
		scopes[i] = row.Scope
	}
	assert.Equal(t, remaining, scopes)
}

func TestSweepExpired(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で失敗しても、消した分は消えたまま残り、次の掃除が残りを消す", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			s, txm := newIsolatedStore(t, "idempotency_keys")
			now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, txm.Do(ctx, func(ctx context.Context) error {
				insertExpiring(ctx, t, s, "oldest", now.Add(-3*time.Hour))
				insertExpiring(ctx, t, s, "older", now.Add(-2*time.Hour))
				insertExpiring(ctx, t, s, "old", now.Add(-time.Hour))
				insertExpiring(ctx, t, s, "alive", now.Add(time.Hour))
				return nil
			}))
			calls := 0
			interrupted := mock_idempotency.NewMockStore(gomock.NewController(t))
			interrupted.EXPECT().DeleteExpired(gomock.Any(), now, int32(1)).AnyTimes().DoAndReturn(
				func(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
					ctx, cancel := context.WithCancel(ctx)
					defer cancel()
					if calls++; calls == 2 {
						cancel()
					}
					return s.DeleteExpired(ctx, cutoff, limit)
				},
			)
			gc := idempotencyuc.NewGC(interrupted, clocktestkit.NewMockClock(t, now), nil)

			total, err := gc.SweepExpired(ctx, 1)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, int64(1), total)
			assert.Equal(t, []string{"older", "old", "alive"}, keyScopes(ctx, t, s))

			total, err = gc.SweepExpired(ctx, 1)
			require.NoError(t, err)
			assert.Equal(t, int64(2), total)
			assert.Equal(t, []string{"alive"}, keyScopes(ctx, t, s))
		})
	})
}

func keyScopes(ctx context.Context, t *testing.T, s *store) []string {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, s.db))
	rows, err := q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "test.find_keys")).
		Order(q.IdempotencyKey.ExpiresAt).
		Find()
	require.NoError(t, err)
	scopes := make([]string, len(rows))
	for i, row := range rows {
		scopes[i] = row.Scope
	}
	return scopes
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(context.Background(), 0))
			require.NoError(t, checkLimit(context.Background(), 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(context.Background(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, checkLimit(ctx, -1), apperror.ErrCanceled)
		})
	})
}

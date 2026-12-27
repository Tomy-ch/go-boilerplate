package txpoc_test

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	updateProduct = `UPDATE "products"`
	insertKey     = `INSERT INTO "idempotency_keys"`
	updateKey     = `UPDATE "idempotency_keys"`
	selectKey     = `FROM "idempotency_keys"`
)

// normalizeGorm は、GORM の 0 行のエラーを NotFound に直し、ほかは pgerror で正規化します。
func normalizeGorm(err error) error {
	if xerrors.Is(err, gorm.ErrRecordNotFound) {
		return xerrors.Join(apperror.ErrNotFound, err)
	}
	return pgerror.NormalizeError(err)
}

func findProduct(ctx context.Context, db *gorm.DB, id uuid.UUID) (*model.Product, error) {
	row, err := takeProduct(ctx, db, id)
	if err != nil {
		return nil, normalizeGorm(err)
	}
	return row, nil
}

func changeProduct(ctx context.Context, db *gorm.DB, id uuid.UUID, version int32) (int32, error) {
	res, err := renameProduct(ctx, db, id, version, "renamed")
	if err != nil {
		return 0, normalizeGorm(err)
	}
	if res.affected == 0 {
		return 0, apperror.ErrConflict
	}
	return res.version, nil
}

func claim(ctx context.Context, db *gorm.DB, scope, key string) (bool, error) {
	claimed, err := claimKey(ctx, db, scope, key)
	if pgerror.IsLockNotAvailable(err) {
		return false, idempotencybndry.ErrLockTimeout
	}
	return claimed, normalizeGorm(err)
}

func findKey(ctx context.Context, db *gorm.DB, scope, key string) (*model.IdempotencyKey, error) {
	row, err := takeKey(ctx, db, scope, key)
	if xerrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil //nolint:nilnil // 「存在しない」を nil, nil で表す契約を確かめる
	}
	if err != nil {
		return nil, normalizeGorm(err)
	}
	return row, nil
}

func finishKey(ctx context.Context, db *gorm.DB, scope, key string) (int64, error) {
	affected, err := completeKey(ctx, db, scope, key, 201, []byte("{}"))
	if err != nil {
		return affected, normalizeGorm(err)
	}
	if affected == 0 {
		return 0, apperror.ErrInternal
	}
	return affected, nil
}

func keyRef(scope, key string) rowRef {
	return rowRef{table: "idempotency_keys", cond: "p.scope = $1 AND p.idempotency_key = $2", args: []any{scope, key}}
}

func currentSequence(ctx context.Context, db *gorm.DB, stream string) (int64, bool, error) {
	row, err := takeSequence(ctx, db, stream)
	if xerrors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, normalizeGorm(err)
	}
	return row.LastSequence, true, nil
}

// outcome は、err を期待値の名前にします。PostgreSQL のエラーを残したまま分類したものは normalizedError です。
func outcome(err error) string {
	var pgErr *pgconn.PgError
	switch {
	case xerrors.Is(err, idempotencybndry.ErrLockTimeout):
		return "ErrLockTimeout"
	case xerrors.As(err, &pgErr) && apperror.IsAppError(err):
		return "normalizedError"
	case xerrors.Is(err, apperror.ErrNotFound):
		return "notFound"
	case xerrors.Is(err, apperror.ErrConflict):
		return "conflict"
	case xerrors.Is(err, apperror.ErrInternal):
		return "internalError"
	}
	return "other"
}

func (e *pgEnv) exec(t *testing.T, sql string) {
	t.Helper()
	_, err := e.admin.Exec(context.Background(), sql)
	require.NoError(t, err)
}

// measure は、use を tx の外で 1 回だけ呼び、その間の通信を返します。
func (e *pgEnv) measure(t *testing.T, use func(ctx context.Context, db *gorm.DB)) txpoc.PGWindow {
	t.Helper()
	ctx := context.Background()
	db := e.gorm(ctx, t)
	mark := e.tap.Mark()
	use(ctx, db)
	return e.tap.Since(mark)
}

// recordBroken は、対象の表が無いときの use のエラーを記録します。
func recordBroken(t *testing.T, id, table string, use func(context.Context, *gorm.DB) error) {
	t.Helper()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
	env.exec(t, "DROP TABLE "+env.table(table))
	var err error
	w := env.measure(t, func(ctx context.Context, db *gorm.DB) { err = use(ctx, db) })
	recordPg(t, id, pgRecord(formGen, w, map[string]any{"result": outcome(err), "sqlState": tapSQLState(w)}))
	requireSQLState(t, err, "42P01")
	require.ErrorIs(t, err, apperror.ErrInternal)
}

func TestPgPoCZeroTake(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行があれば、その行を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			env.seedProducts(context.Background(), t, row, newProduct(t, 2, "p2"))
			var got *model.Product
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { got, err = findProduct(ctx, db, row.ID) })
			require.NoError(t, err)
			require.Equal(t, row.ID, got.ID)
			recordPg(t, "PG-Z01/found", pgRecord(formGen, w, map[string]any{
				"result": "row", "rowsReturned": tapReturned(t, w, selectProduct),
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行が無ければ、NotFound を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedProducts(context.Background(), t, newProduct(t, 1, "p1"))
			absent := newProduct(t, 1, "p2")
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { _, err = findProduct(ctx, db, absent.ID) })
			source := "other"
			if xerrors.Is(err, gorm.ErrRecordNotFound) {
				source = "ErrRecordNotFound"
			}
			recordPg(t, "PG-Z01/zero-rows", pgRecord(formGen, w, map[string]any{
				"result": outcome(err), "rowsReturned": tapReturned(t, w, selectProduct), "sourceError": source,
			}))
		})

		t.Run("表が無ければ、NotFound ではなく正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			id := newProduct(t, 1, "p1").ID
			recordBroken(t, "PG-Z01/db-error", "products", func(ctx context.Context, db *gorm.DB) error {
				row, err := findProduct(ctx, db, id)
				assert.Nil(t, row)
				return err
			})
		})
	})
}

func TestPgPoCZeroUpdate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行があれば、新しい version を返し、ほかの行を変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row, other := newProduct(t, 1, "p1"), newProduct(t, 2, "p2")
			env.seedProducts(ctx, t, row, other)
			before, otherBefore := env.existingRow(ctx, t, row.ID), env.existingRow(ctx, t, other.ID)
			var version int32
			res := env.observeWrite(t, row.ID, func(ctx context.Context, db *gorm.DB) error {
				var err error
				version, err = changeProduct(ctx, db, row.ID, 1)
				return err
			}, nil)
			assertCommitted(t, before, res)
			assert.Equal(t, otherBefore, env.existingRow(ctx, t, other.ID))
			recordPg(t, "PG-Z02/found", pgRecord(formGen, res.window, map[string]any{
				"result": "version", "returnedVersion": version, "rowsAffected": tapRows(t, res.window, updateProduct),
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行が無ければ、競合を返し、ほかの行を変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			other, absent := newProduct(t, 1, "p1"), newProduct(t, 1, "p2")
			env.seedProducts(ctx, t, other)
			before := env.existingRow(ctx, t, other.ID)
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { _, err = changeProduct(ctx, db, absent.ID, 1) })
			recordPg(t, "PG-Z02/zero-rows", pgRecord(formGen, w, map[string]any{
				"result": outcome(err), "rowsAffected": tapRows(t, w, updateProduct),
			}))
			assert.Equal(t, before, env.existingRow(ctx, t, other.ID))
		})

		t.Run("version が古ければ、競合を返し、行を変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			row.LockVersion = 3
			env.seedProducts(ctx, t, row)
			before := env.existingRow(ctx, t, row.ID)
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { _, err = changeProduct(ctx, db, row.ID, 2) })
			require.ErrorIs(t, err, apperror.ErrConflict)
			assert.Zero(t, tapRows(t, w, updateProduct))
			assert.Equal(t, before, env.existingRow(ctx, t, row.ID))
		})

		t.Run("表が無ければ、競合ではなく正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			id := newProduct(t, 1, "p1").ID
			recordBroken(t, "PG-Z02/db-error", "products", func(ctx context.Context, db *gorm.DB) error {
				version, err := changeProduct(ctx, db, id, 1)
				assert.Zero(t, version)
				return err
			})
		})
	})
}

// observeClaim は、キーの登録を 1 つの tx で行い、戻り値と影響した行の数を記録します。別の scope の同じキーは変わりません。
func (e *pgEnv) observeClaim(t *testing.T, id string) writeResult {
	t.Helper()
	other := e.keyRow(t, otherScope, "k1")
	var claimed bool
	res := e.observeRow(t, keyRef(keyScope, "k1"), func(ctx context.Context, db *gorm.DB) error {
		var err error
		claimed, err = claim(ctx, db, keyScope, "k1")
		return err
	}, nil)
	assert.Equal(t, other, e.keyRow(t, otherScope, "k1"))
	recordPg(t, id, pgRecord(formGenClause, res.window, map[string]any{
		"result": claimed, "rowsAffected": tapRows(t, res.window, insertKey),
	}))
	return res
}

// failClaim は、1 つの tx で setup を送ってからキーを登録し、want を含むエラーで終わって tx が取り消されることを記録します。
func (e *pgEnv) failClaim(ctx context.Context, t *testing.T, id, setup string, want error) {
	t.Helper()
	var (
		claimed  bool
		claimErr error
	)
	mark := e.tap.Mark()
	err := e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
		if setup != "" {
			if err := execInTx(ctx, setup); err != nil {
				return err
			}
		}
		claimed, claimErr = claim(ctx, db, keyScope, "k1")
		return claimErr
	})
	w := e.tap.Since(mark)
	require.ErrorIs(t, claimErr, want)
	require.ErrorIs(t, err, want)
	assert.False(t, claimed)
	recordPg(t, id, pgRecord(formGenClause, w, map[string]any{"result": outcome(claimErr), "sqlState": tapSQLState(w)}))
}

// waitsFor は、測る側の接続が、pid の接続の持つロックを待つところを見つけたかを、hangLimit まで調べて返します。
func (e *pgEnv) waitsFor(ctx context.Context, pid int) bool {
	return settled(func() bool {
		var n int
		err := e.admin.QueryRow(ctx,
			"SELECT count(*) FROM pg_stat_activity WHERE application_name = $1 AND $2 = ANY(pg_blocking_pids(pid))", e.schema, pid,
		).Scan(&n)
		return err == nil && n > 0
	})
}

func (e *pgEnv) seedKey(t *testing.T, scope, key string) {
	t.Helper()
	ctx := context.Background()
	claimed, err := claimKey(ctx, e.gorm(ctx, t), scope, key)
	require.NoError(t, err)
	require.True(t, claimed)
}

// seedFinishedKey は、別の scope に、完了した同じキーを入れます。scope を見ない書き方なら、この行を読むか変えます。
func (e *pgEnv) seedFinishedKey(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	e.seedKey(t, otherScope, "k1")
	_, err := completeKey(ctx, e.gorm(ctx, t), otherScope, "k1", 200, []byte("[]"))
	require.NoError(t, err)
}

func (e *pgEnv) keyRow(t *testing.T, scope, key string) string {
	t.Helper()
	row, err := e.storedRow(context.Background(), keyRef(scope, key))
	require.NoError(t, err)
	return row
}

func TestPgPoCZeroClaim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ、1 行を入れて true を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, otherScope, "k1")
			assertCommitted(t, "", env.observeClaim(t, "PG-Z03/claimed"))
		})

		t.Run("同じキーがあれば、何も入れずに false を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, keyScope, "k1")
			before := env.keyRow(t, keyScope, "k1")
			require.NotEmpty(t, before)
			res := env.observeClaim(t, "PG-Z03/already-exists")
			assert.Equal(t, before, res.inTx)
			assert.Equal(t, before, res.afterward)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の tx が同じキーを未確定で持つと、時間切れを専用のエラーで返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			// 直列化の順番を待つ時間は、期限に含めない。
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			holder, err := env.admin.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
			_, err = holder.Exec(ctx, "INSERT INTO "+env.table("idempotency_keys")+
				" (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)"+
				" VALUES ($1, 'k1', 'POST', '/samples', 'x', 'claimed', now())", keyScope)
			require.NoError(t, err)
			var holderPID int
			require.NoError(t, holder.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&holderPID))
			blocked := make(chan bool, 1)
			go func() { blocked <- env.waitsFor(ctx, holderPID) }()
			setup := "SET LOCAL lock_timeout = '1s'"
			env.failClaim(ctx, t, "PG-Z03/lock-timeout", setup, idempotencybndry.ErrLockTimeout)
			assert.True(t, <-blocked, "登録が、キーを持つ tx を待っていない")

			// 相手が手放すと同じ登録が通ることで、時間切れの理由がこの tx だけだったと分かる。
			require.NoError(t, holder.Rollback(ctx))
			require.NoError(t, env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
				if err := execInTx(ctx, setup); err != nil {
					return err
				}
				claimed, err := claim(ctx, db, keyScope, "k1")
				assert.True(t, claimed)
				return err
			}))
		})

		t.Run("主キーの重複は、「既にある」ではなく正規化したエラーで返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.exec(t, "ALTER TABLE "+env.table("idempotency_keys")+" ALTER COLUMN id SET DEFAULT '"+sampleID+"'")
			env.seedKey(t, keyScope, "k2")
			env.failClaim(context.Background(), t, "PG-Z03/other-constraint", "", apperror.ErrConflict)
		})

		t.Run("表が無ければ、正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.exec(t, "DROP TABLE "+env.table("idempotency_keys"))
			env.failClaim(context.Background(), t, "PG-Z03/db-error", "", apperror.ErrInternal)
		})
	})
}

func TestPgPoCZeroGet(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーがあれば、その記録を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedFinishedKey(t)
			env.seedKey(t, keyScope, "k1")
			var got *model.IdempotencyKey
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { got, err = findKey(ctx, db, keyScope, "k1") })
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, &model.IdempotencyKey{Status: "claimed", RequestFingerprint: []byte{1}}, got)
			recordPg(t, "PG-Z04/found", pgRecord(formGen, w, map[string]any{
				"result": "record", "rowsReturned": tapReturned(t, w, selectKey),
			}))
		})

		t.Run("キーが無ければ、nil と、エラーなしを返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedFinishedKey(t)
			env.seedKey(t, keyScope, "k2")
			var got *model.IdempotencyKey
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { got, err = findKey(ctx, db, keyScope, "k1") })
			require.NoError(t, err)
			require.Nil(t, got)
			recordPg(t, "PG-Z04/zero-rows", pgRecord(formGen, w, map[string]any{
				"result": "nil,nil", "rowsReturned": tapReturned(t, w, selectKey),
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無ければ、nil と nil ではなく正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			recordBroken(t, "PG-Z04/db-error", "idempotency_keys", func(ctx context.Context, db *gorm.DB) error {
				row, err := findKey(ctx, db, keyScope, "k1")
				assert.Nil(t, row)
				return err
			})
		})
	})
}

func TestPgPoCZeroComplete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録済みのキーがあれば、結果と DB の時刻を保存し、別の scope の同じキーを変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, keyScope, "k1")
			env.seedKey(t, otherScope, "k1")
			ref := keyRef(keyScope, "k1")
			before, other := env.keyRow(t, keyScope, "k1"), env.keyRow(t, otherScope, "k1")
			var (
				affected int64
				atNow    bool
			)
			res := env.observeRow(t, ref, func(ctx context.Context, db *gorm.DB) error {
				var err error
				if affected, err = finishKey(ctx, db, keyScope, "k1"); err != nil {
					return err
				}
				atNow, err = env.atTxNow(ctx, ref, "completed_at = now()")
				return err
			}, nil)
			assertCommitted(t, before, res)
			assert.Equal(t, int64(1), affected)
			assert.True(t, atNow)
			assert.Contains(t, sentShape(t, res.window, updateKey), `"completed_at"=NOW()`)
			assert.Equal(t, other, env.keyRow(t, otherScope, "k1"))
			recordPg(t, "PG-Z05/found", pgRecord(formGen, res.window, map[string]any{
				"result": "ok", "rowsAffected": tapRows(t, res.window, updateKey),
			}))
			got, err := takeKey(ctx, env.gorm(ctx, t), keyScope, "k1")
			require.NoError(t, err)
			assert.Equal(t, &model.IdempotencyKey{
				Status: "completed", ResponseStatus: new(int32(201)), ResponsePayload: new([]byte("{}")), RequestFingerprint: []byte{1},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ、内部エラーを返し、ほかのキーと別の scope の同じキーを変えない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, keyScope, "k2")
			env.seedKey(t, otherScope, "k1")
			otherKey, other := env.keyRow(t, keyScope, "k2"), env.keyRow(t, otherScope, "k1")
			var affected int64
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { affected, err = finishKey(ctx, db, keyScope, "k1") })
			assert.Zero(t, affected)
			recordPg(t, "PG-Z05/zero-rows", pgRecord(formGen, w, map[string]any{
				"result": outcome(err), "rowsAffected": tapRows(t, w, updateKey),
			}))
			assert.Equal(t, otherKey, env.keyRow(t, keyScope, "k2"))
			assert.Equal(t, other, env.keyRow(t, otherScope, "k1"))
		})

		t.Run("表が無ければ、正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			recordBroken(t, "PG-Z05/db-error", "idempotency_keys", func(ctx context.Context, db *gorm.DB) error {
				affected, err := finishKey(ctx, db, keyScope, "k1")
				assert.Zero(t, affected)
				return err
			})
		})
	})
}

func TestPgPoCZeroCurrent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("採番済みなら、位置と true を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.exec(t, "INSERT INTO "+env.table("realtime_stream_sequences")+" VALUES ('s1', 5), ('s2', 9)")
			var position int64
			var found bool
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { position, found, err = currentSequence(ctx, db, "s1") })
			require.NoError(t, err)
			require.True(t, found)
			recordPg(t, "PG-Z06/found", pgRecord(formGen, w, map[string]any{"result": "position,true,nil", "position": position}))
		})

		t.Run("採番が無ければ、0 と false と、エラーなしを返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.exec(t, "INSERT INTO "+env.table("realtime_stream_sequences")+" VALUES ('s2', 9)")
			var position int64
			var found bool
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { position, found, err = currentSequence(ctx, db, "s1") })
			require.NoError(t, err)
			require.False(t, found)
			recordPg(t, "PG-Z06/zero-rows", pgRecord(formGen, w, map[string]any{"result": "0,false,nil", "position": position}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無ければ、0 と false ではなく正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			recordBroken(t, "PG-Z06/db-error", "realtime_stream_sequences", func(ctx context.Context, db *gorm.DB) error {
				position, found, err := currentSequence(ctx, db, "s1")
				assert.Zero(t, position)
				assert.False(t, found)
				return err
			})
		})
	})
}

package txpoc_test

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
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

type claimRun struct {
	claimed bool
	err     error
	window  txpoc.PGWindow
}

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

func changeProduct(ctx context.Context, db *gorm.DB, id uuid.UUID) (int32, error) {
	res, err := renameProduct(ctx, db, id, 1, "renamed")
	if err != nil {
		return 0, normalizeGorm(err)
	}
	if res.affected == 0 {
		return 0, apperror.ErrConflict
	}
	return res.version, nil
}

func claim(ctx context.Context, db *gorm.DB, key string) (bool, error) {
	claimed, err := claimKey(ctx, db, key)
	if pgerror.IsLockNotAvailable(err) {
		return false, idempotencybndry.ErrLockTimeout
	}
	return claimed, normalizeGorm(err)
}

func findKey(ctx context.Context, db *gorm.DB, key string) (*model.IdempotencyKey, error) {
	row, err := takeKey(ctx, db, key)
	if xerrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil //nolint:nilnil // 「存在しない」を nil, nil で表す契約を確かめる
	}
	if err != nil {
		return nil, normalizeGorm(err)
	}
	return row, nil
}

func finishKey(ctx context.Context, db *gorm.DB, key string) error {
	affected, err := completeKey(ctx, db, key, 201, []byte("{}"))
	if err != nil {
		return normalizeGorm(err)
	}
	if affected == 0 {
		return apperror.ErrInternal
	}
	return nil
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
				_, err := findProduct(ctx, db, id)
				return err
			})
		})
	})
}

func TestPgPoCZeroUpdate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行があれば、新しい version を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			env.seedProducts(context.Background(), t, row)
			var version int32
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { version, err = changeProduct(ctx, db, row.ID) })
			require.NoError(t, err)
			recordPg(t, "PG-Z02/found", pgRecord(formGen, w, map[string]any{
				"result": "version", "returnedVersion": version, "rowsAffected": tapRows(t, w, updateProduct),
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
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { _, err = changeProduct(ctx, db, absent.ID) })
			recordPg(t, "PG-Z02/zero-rows", pgRecord(formGen, w, map[string]any{
				"result": outcome(err), "rowsAffected": tapRows(t, w, updateProduct),
			}))
			assert.Equal(t, before, env.existingRow(ctx, t, other.ID))
		})

		t.Run("表が無ければ、競合ではなく正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			id := newProduct(t, 1, "p1").ID
			recordBroken(t, "PG-Z02/db-error", "products", func(ctx context.Context, db *gorm.DB) error {
				_, err := changeProduct(ctx, db, id)
				return err
			})
		})
	})
}

// runClaim は、1 つの tx で setup を送ってから、キーを登録します。登録に失敗したら tx を取り消します。
func (e *pgEnv) runClaim(t *testing.T, setup string) claimRun {
	t.Helper()
	var run claimRun
	mark := e.tap.Mark()
	err := e.inTx(context.Background(), func(ctx context.Context, db *gorm.DB) error {
		if setup != "" {
			tx, err := ctxTx(ctx)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, setup); err != nil {
				return err
			}
		}
		run.claimed, run.err = claim(ctx, db, "k1")
		return run.err
	})
	run.window = e.tap.Since(mark)
	if run.err == nil {
		require.NoError(t, err)
	} else {
		require.ErrorIs(t, err, run.err)
	}
	return run
}

// recordClaim は、エラーなく終わった登録の戻り値と、影響した行の数を記録します。
func (e *pgEnv) recordClaim(t *testing.T, id string) {
	t.Helper()
	run := e.runClaim(t, "")
	require.NoError(t, run.err)
	recordPg(t, id, pgRecord(formGenClause, run.window, map[string]any{
		"result": run.claimed, "rowsAffected": tapRows(t, run.window, insertKey),
	}))
	var stored int
	require.NoError(t, e.admin.QueryRow(context.Background(), "SELECT count(*) FROM "+e.table("idempotency_keys")).Scan(&stored))
	assert.Equal(t, 1, stored)
}

func (e *pgEnv) recordClaimError(t *testing.T, id, setup string) {
	t.Helper()
	run := e.runClaim(t, setup)
	assert.False(t, run.claimed)
	recordPg(t, id, pgRecord(formGenClause, run.window, map[string]any{
		"result": outcome(run.err), "sqlState": tapSQLState(run.window),
	}))
}

func (e *pgEnv) seedKey(t *testing.T, key string) {
	t.Helper()
	ctx := context.Background()
	claimed, err := claimKey(ctx, e.gorm(ctx, t), key)
	require.NoError(t, err)
	require.True(t, claimed)
}

func TestPgPoCZeroClaim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ、1 行を入れて true を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.recordClaim(t, "PG-Z03/claimed")
		})

		t.Run("同じキーがあれば、何も入れずに false を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, "k1")
			env.recordClaim(t, "PG-Z03/already-exists")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の tx が同じキーを未確定で持つと、時間切れを専用のエラーで返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			holder, err := env.admin.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = holder.Rollback(ctx) }()
			_, err = holder.Exec(ctx, "INSERT INTO "+env.table("idempotency_keys")+
				" (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)"+
				" VALUES ($1, 'k1', 'POST', '/samples', 'x', 'claimed', now())", keyScope)
			require.NoError(t, err)
			env.recordClaimError(t, "PG-Z03/lock-timeout", "SET LOCAL lock_timeout = '200ms'")
		})

		t.Run("主キーの重複は、「既にある」ではなく正規化したエラーで返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.exec(t, "ALTER TABLE "+env.table("idempotency_keys")+" ALTER COLUMN id SET DEFAULT '"+sampleID+"'")
			env.seedKey(t, "k2")
			env.recordClaimError(t, "PG-Z03/other-constraint", "")
		})

		t.Run("表が無ければ、正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.exec(t, "DROP TABLE "+env.table("idempotency_keys"))
			env.recordClaimError(t, "PG-Z03/db-error", "")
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
			env.seedKey(t, "k1")
			var got *model.IdempotencyKey
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { got, err = findKey(ctx, db, "k1") })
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
			env.seedKey(t, "k2")
			var got *model.IdempotencyKey
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { got, err = findKey(ctx, db, "k1") })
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
				_, err := findKey(ctx, db, "k1")
				return err
			})
		})
	})
}

func TestPgPoCZeroComplete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録済みのキーがあれば、結果を保存して終わる", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, "k1")
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { err = finishKey(ctx, db, "k1") })
			require.NoError(t, err)
			recordPg(t, "PG-Z05/found", pgRecord(formGen, w, map[string]any{
				"result": "ok", "rowsAffected": tapRows(t, w, updateKey),
			}))
			got, err := findKey(ctx, env.gorm(ctx, t), "k1")
			require.NoError(t, err)
			assert.Equal(t, &model.IdempotencyKey{
				Status: "completed", ResponseStatus: new(int32(201)), ResponsePayload: new([]byte("{}")), RequestFingerprint: []byte{1},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ、内部エラーを返し、ほかのキーを変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedKey(t, "k2")
			var err error
			w := env.measure(t, func(ctx context.Context, db *gorm.DB) { err = finishKey(ctx, db, "k1") })
			recordPg(t, "PG-Z05/zero-rows", pgRecord(formGen, w, map[string]any{
				"result": outcome(err), "rowsAffected": tapRows(t, w, updateKey),
			}))
			other, err := findKey(ctx, env.gorm(ctx, t), "k2")
			require.NoError(t, err)
			require.NotNil(t, other)
			assert.Equal(t, "claimed", other.Status)
		})

		t.Run("表が無ければ、正規化したエラーを返す", func(t *testing.T) {
			t.Parallel()
			recordBroken(t, "PG-Z05/db-error", "idempotency_keys", func(ctx context.Context, db *gorm.DB) error {
				return finishKey(ctx, db, "k1")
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
				_, _, err := currentSequence(ctx, db, "s1")
				return err
			})
		})
	})
}

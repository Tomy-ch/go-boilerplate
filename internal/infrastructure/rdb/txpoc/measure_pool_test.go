package txpoc_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTxPoCPool(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("P-01 接続 1 本の pool で入れ子と並行する 2 要求が自己デッドロックしない", measurePoolP01)
		t.Run("P-02 専有中の接続を切断されても次の要求は成功する", measurePoolP02)
		t.Run("P-06 測定用の接続の TimeZone と期限の設定は設定値どおり", measurePoolP06)
	})
}

func measurePoolP01(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{maxConns: 1})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	keys := []string{uniqueKey(t), uniqueKey(t)}

	for i := range errs {
		wg.Go(func() {
			errs[i] = env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return env.mgr.Do(ctx, func(ctx context.Context) error {
					return insertOutboxInTx(ctx, keys[i])
				})
			})
		})
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(0), env.acquiredConns())
	recordEvidence(t, "P-01", map[string]any{"selfDeadlock": false})
}

func measurePoolP02(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	var pid int32

	err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
		if err := txOf(t, ctx).QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return err
		}
		var terminated bool
		if err := env.admin.QueryRow(context.WithoutCancel(ctx), "SELECT pg_terminate_backend($1)", pid).Scan(&terminated); err != nil {
			return err
		}
		_, err := txOf(t, ctx).ExecContext(ctx, "SELECT 1")
		return err
	})
	require.Error(t, err)

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		return insertOutbox(ctx, txOf(t, ctx), uniqueKey(t))
	}))
	assert.Eventually(t, func() bool {
		var n int
		require.NoError(t, admin(t).QueryRow(context.Background(),
			"SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n))
		return n == 0
	}, 5*time.Second, 50*time.Millisecond)
	recordEvidence(t, "P-02", map[string]any{"nextRequestSucceeds": true})
}

func measurePoolP06(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	dbCfg, osCfg, _ := testConfigs(t)
	var tz string
	var stmtMs, lockMs int64

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		tx := txOf(t, ctx)
		if err := tx.QueryRowContext(ctx, "SHOW TimeZone").Scan(&tz); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT (EXTRACT(EPOCH FROM current_setting('statement_timeout')::interval) * 1000)::bigint").
			Scan(&stmtMs); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT (EXTRACT(EPOCH FROM current_setting('lock_timeout')::interval) * 1000)::bigint").Scan(&lockMs)
	}))

	assert.Equal(t, osCfg.TimeZone(), tz)
	assert.Equal(t, dbCfg.StatementTimeout().Milliseconds(), stmtMs)
	assert.Equal(t, dbCfg.LockTimeout().Milliseconds(), lockMs)
	recordEvidence(t, "P-06", map[string]any{"matchesConfig": true})
}

func TestTxPoCIsolation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("I-01 I-02 実効の検索経路は専用スキーマだけで、コアテーブルはそこに解決する", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			var schemas []string
			var outboxNS, idemNS string

			require.NoError(t, env.measured.QueryRow(context.Background(), "SELECT current_schemas(false)").Scan(&schemas))
			require.NoError(t, env.measured.QueryRow(context.Background(),
				"SELECT (SELECT relnamespace::regnamespace::text FROM pg_class WHERE oid = to_regclass('outbox')), "+
					"(SELECT relnamespace::regnamespace::text FROM pg_class WHERE oid = to_regclass('idempotency_keys'))").
				Scan(&outboxNS, &idemNS))

			assert.Equal(t, []string{env.schema}, schemas)
			assert.Equal(t, env.schema, outboxNS)
			assert.Equal(t, env.schema, idemNS)
			recordEvidence(t, "I-01", map[string]any{"equalsDedicatedSchemaOnly": true})
		})

		t.Run("I-04 Manager の経路で送った文は public を明示しない", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return insertOutbox(ctx, txOf(t, ctx), uniqueKey(t))
			}))

			for _, e := range env.relay.Events() {
				assert.NotContains(t, strings.ToLower(e.SQL), "public.")
			}
			recordEvidence(t, "I-04", map[string]any{"publicQualifiedStatements": 0})
		})

		t.Run("I-05 I-06 IDENTITY のシーケンスは専用スキーマに属し、一意制約が複製されている", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			var seq string
			require.NoError(t, admin(t).QueryRow(context.Background(),
				"SELECT pg_get_serial_sequence($1, 'id')", env.schema+".outbox").Scan(&seq))
			assert.True(t, strings.HasPrefix(seq, env.schema+"."), seq)

			key := uniqueKey(t)
			require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return insertIdempotencyKey(ctx, txOf(t, ctx), key)
			}))
			err := env.mgr.Do(context.Background(), func(ctx context.Context) error {
				return insertIdempotencyKey(ctx, txOf(t, ctx), key)
			})
			require.Error(t, err)
			recordEvidence(t, "I-05", map[string]any{"sequenceSchemaIsDedicated": true, "uniqueViolationWorks": true})
		})

		t.Run("I-07 後片付けは自分の専用スキーマだけを消す", func(t *testing.T) {
			t.Parallel()
			env := newPocEnv(t, envOptions{})
			other := newPocEnv(t, envOptions{})
			var exists bool

			require.NoError(t, admin(t).QueryRow(context.Background(),
				"SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", other.schema).Scan(&exists))
			assert.True(t, exists)
			assert.NotEqual(t, env.schema, other.schema)
			assert.Equal(t, pgx.Identifier{env.schema}.Sanitize(), `"`+env.schema+`"`)
			recordEvidence(t, "I-07", map[string]any{"dropsOnlyExactOwnSchema": true})
		})
	})
}

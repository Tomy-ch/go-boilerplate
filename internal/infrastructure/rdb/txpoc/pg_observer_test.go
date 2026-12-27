package txpoc_test

import (
	"context"
	"database/sql"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func observeWarm(t *testing.T, env *pgEnv, run func(context.Context, *sql.Conn) error) txpoc.PGWindow {
	t.Helper()
	ctx := context.Background()
	conn, err := env.sqlDB.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, run(ctx, conn))
	mark := env.tap.Mark()
	require.NoError(t, run(ctx, conn))
	return env.tap.Since(mark)
}

func recordObserver(t *testing.T, id string, w txpoc.PGWindow) {
	t.Helper()
	recordPg(t, id, pgverify.Record{
		Reached: true, Form: "none", Events: w.Events, Observers: []string{pgObserverTap},
		Observed: map[string]any{"statements": w.Statements(), "binds": w.Binds(), "roundTrips": w.RoundTrips},
	})
}

func TestPgPoCObserver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単純問い合わせの SELECT は、文 1・bind 0・往復 1 と数える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			w := observeWarm(t, env, func(ctx context.Context, conn *sql.Conn) error {
				var n int
				return conn.QueryRowContext(ctx, "SELECT 1", pgx.QueryExecModeSimpleProtocol).Scan(&n)
			})
			recordObserver(t, "PG-O01/simple", w)
		})

		t.Run("引数 3 個の SELECT は、文 1・bind 3・往復 1 と数える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			w := observeWarm(t, env, func(ctx context.Context, conn *sql.Conn) error {
				var n int
				return conn.QueryRowContext(ctx, "SELECT $1::int4 + $2::int4 + $3::int4", 1, 2, 3).Scan(&n)
			})
			recordObserver(t, "PG-O01/bound", w)
		})

		t.Run("UPDATE と SELECT を順に送ると、文 2・往復 2 と数える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			w := observeWarm(t, env, func(ctx context.Context, conn *sql.Conn) error {
				if _, err := conn.ExecContext(ctx, "UPDATE observer_probe SET n = $1 WHERE id = $2", 11, 1); err != nil {
					return err
				}
				var n int
				return conn.QueryRowContext(ctx, "SELECT n FROM observer_probe WHERE id = $1", 1).Scan(&n)
			})
			recordObserver(t, "PG-O01/pair", w)
		})
	})
}

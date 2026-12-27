package txpoc_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	copyWait = 10 * time.Second
	copyPoll = 10 * time.Millisecond
)

var (
	errTapRollback = xerrors.New("roll back")
	errNotPgx      = xerrors.New("not a pgx connection")
)

func eventKinds(w txpoc.PGWindow) []string {
	kinds := make([]string, 0, len(w.Events))
	for _, e := range w.Events {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func copyProbe(ctx context.Context, conn *sql.Conn, rows [][]any) error {
	return conn.Raw(func(dc any) error {
		c, ok := dc.(*stdlib.Conn)
		if !ok {
			return errNotPgx
		}
		_, err := c.Conn().CopyFrom(ctx,
			pgx.Identifier{"observer_probe"}, []string{"id", "n"}, pgx.CopyFromRows(rows))
		return err
	})
}

func requireSQLState(t *testing.T, err error, want string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, want, pgErr.Code)
}

func awaitCopy(t *testing.T, gate *txpoc.PGCopyGate, done <-chan error) {
	t.Helper()
	select {
	case <-gate.Forwarded:
	case err := <-done:
		require.Fail(t, "COPY が止まる前に終わった", "%v", err)
	case <-time.After(copyWait):
		require.Fail(t, "COPY のデータが DB へ送られない")
	}
}

func awaitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(copyWait):
		require.Fail(t, "COPY が終わらない")
		return nil
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestPgPoCTap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("COMMIT した tx は、同じ番号の開始・文・結果・COMMIT として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			require.NoError(t, env.mgr.Do(context.Background(), func(context.Context) error { return nil }))
			mark := env.tap.Mark()
			require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
				tx, _ := txpoc.TxFromContext(ctx)
				_, err := tx.ExecContext(ctx, "UPDATE observer_probe SET n = 11")
				return err
			}))

			w := env.tap.Since(mark)
			require.Equal(t, []string{"txBegin", "sent", "result", "txCommit"}, eventKinds(w))
			for i, op := range []int{1, 2, 2, 3} {
				assert.Equal(t, op, w.Events[i].OpSeq)
				assert.Equal(t, 1, w.Events[i].TxSeq)
				assert.Equal(t, 1, w.Events[i].ConnSeq)
			}
			require.NotNil(t, w.Events[2].RowsAffected)
			assert.Equal(t, int64(1), *w.Events[2].RowsAffected)
		})

		t.Run("取り消した tx は ROLLBACK として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			mark := env.tap.Mark()
			require.ErrorIs(t, env.mgr.Do(context.Background(), func(context.Context) error { return errTapRollback }),
				errTapRollback)
			assert.Equal(t, []string{"txBegin", "txRollback"}, eventKinds(env.tap.Since(mark)))
		})

		t.Run("COPY は、受け入れ・データ・完了の順に見え、止めている間は完了しない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			ctx := context.Background()
			conn, err := env.sqlDB.Conn(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			require.NoError(t, copyProbe(ctx, conn, [][]any{{2, 20}}))

			defer func() { _ = env.tap.Close() }()
			gate, err := env.tap.HoldCopy()
			require.NoError(t, err)
			mark := env.tap.Mark()
			done := make(chan error, 1)
			go func() { done <- copyProbe(ctx, conn, [][]any{{3, 30}, {4, 40}}) }()
			awaitCopy(t, gate, done)
			assert.NotContains(t, eventKinds(env.tap.Since(mark)), "copyDone")
			close(gate.Release)
			require.NoError(t, awaitDone(t, done))
			assert.True(t, isClosed(gate.Resumed))

			w := env.tap.Since(mark)
			kinds := eventKinds(w)
			require.GreaterOrEqual(t, len(kinds), 3)
			assert.Equal(t, []string{"copyAccepted", "copyData", "copyDone"}, kinds[len(kinds)-3:])
			last := w.Events[len(w.Events)-1]
			require.NotNil(t, last.RowsAffected)
			assert.Equal(t, int64(2), *last.RowsAffected)
		})

		t.Run("初めての文は、準備の往復が 1 回増え、文の数は増えない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			ctx := context.Background()
			conn, err := env.sqlDB.Conn(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()

			mark := env.tap.Mark()
			var n int
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT $1::int4", 1).Scan(&n))
			w := env.tap.Since(mark)
			assert.Equal(t, 2, w.RoundTrips)
			assert.Equal(t, 1, w.Statements())
			assert.Equal(t, []int{1}, w.Binds())
		})

		t.Run("pool が貸し出しの前に送る確認は、文にも往復にも数えない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			ctx := context.Background()
			conn, err := env.sqlDB.Conn(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			var n int
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT $1::int4", 1).Scan(&n))

			mark := env.tap.Mark()
			require.NoError(t, conn.Raw(func(dc any) error {
				c, ok := dc.(*stdlib.Conn)
				if !ok {
					return errNotPgx
				}
				return c.Conn().Ping(ctx)
			}))
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT $1::int4", 1).Scan(&n))
			w := env.tap.Since(mark)
			assert.Equal(t, 1, w.Statements())
			assert.Equal(t, 1, w.RoundTrips)
		})

		t.Run("文に埋め込まれた値は、出来事に残らない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			mark := env.tap.Mark()
			_, err := env.sqlDB.ExecContext(context.Background(), "SELECT 'it''s hidden', 42")
			require.NoError(t, err)
			w := env.tap.Since(mark)
			require.NotEmpty(t, w.Events)
			assert.Equal(t, "SELECT ?, ?", w.Events[0].SQLShape)

			mark = env.tap.Mark()
			_, err = env.sqlDB.ExecContext(context.Background(), "SELECT $値$hidden$値$")
			require.NoError(t, err)
			w = env.tap.Since(mark)
			require.NotEmpty(t, w.Events)
			assert.Equal(t, "?", w.Events[0].SQLShape)

			mark = env.tap.Mark()
			_, err = env.sqlDB.ExecContext(context.Background(), "SELECT 1.5, 2e9")
			require.NoError(t, err)
			w = env.tap.Since(mark)
			require.NotEmpty(t, w.Events)
			assert.Equal(t, "SELECT ?, ?", w.Events[0].SQLShape)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("準備で失敗した文も、送信と SQLSTATE を持つ結果として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			mark := env.tap.Mark()
			_, err := env.sqlDB.ExecContext(context.Background(), "UPDATE no_such_table SET n = $1", 1)
			requireSQLState(t, err, "42P01")

			w := env.tap.Since(mark)
			require.Equal(t, []string{"sent", "result"}, eventKinds(w))
			assert.Zero(t, w.Statements())
			assert.Equal(t, "42P01", w.Events[1].SQLState)
		})

		t.Run("実行で失敗した文は、SQLSTATE を持つ結果として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			mark := env.tap.Mark()
			_, err := env.sqlDB.ExecContext(context.Background(), "INSERT INTO observer_probe (id, n) VALUES ($1, $2)", 1, 1)
			requireSQLState(t, err, "23505")

			w := env.tap.Since(mark)
			require.Equal(t, []string{"sent", "result"}, eventKinds(w))
			assert.Equal(t, []int{2}, w.Binds())
			assert.Equal(t, "23505", w.Events[1].SQLState)
		})

		t.Run("断られた COPY は止めず、エラーと次の文がそのまま届く", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			ctx := context.Background()
			conn, err := env.sqlDB.Conn(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			_, err = conn.ExecContext(ctx, "SET default_transaction_read_only = on")
			require.NoError(t, err)

			gate, err := env.tap.HoldCopy()
			require.NoError(t, err)
			mark := env.tap.Mark()
			requireSQLState(t, copyProbe(ctx, conn, [][]any{{5, 50}}), "25006")
			assert.NotContains(t, eventKinds(env.tap.Since(mark)), "copyData")
			var n int
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT 1").Scan(&n))
			assert.False(t, isClosed(gate.Forwarded), "断られた COPY のデータを、受け入れたものとして止めた")
		})

		t.Run("止めている間にクライアントが切れると、DB との接続も切り、COPY は完了しない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			conn, err := env.sqlDB.Conn(context.Background())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			defer func() { _ = env.tap.Close() }()
			require.NoError(t, copyProbe(context.Background(), conn, [][]any{{7, 70}}))

			gate, err := env.tap.HoldCopy()
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			mark := env.tap.Mark()
			done := make(chan error, 1)
			go func() { done <- copyProbe(ctx, conn, [][]any{{8, 80}}) }()
			awaitCopy(t, gate, done)
			cancel()
			require.Error(t, awaitDone(t, done))
			require.Eventually(t, func() bool { return env.tap.Conns() == 0 }, copyWait, copyPoll)
			close(gate.Release)
			assert.False(t, isClosed(gate.Resumed))
			assert.NotContains(t, eventKinds(env.tap.Since(mark)), "copyDone")
		})

		t.Run("止めたまま観測器を閉じても、待ち続けない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			ctx := context.Background()
			conn, err := env.sqlDB.Conn(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()

			defer func() { _ = env.tap.Close() }()
			gate, err := env.tap.HoldCopy()
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() { done <- copyProbe(ctx, conn, [][]any{{6, 60}}) }()
			awaitCopy(t, gate, done)
			require.NoError(t, env.tap.Close())
			require.Error(t, awaitDone(t, done))
		})
	})
}

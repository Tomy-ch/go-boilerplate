package txpoc_test

import (
	"context"
	"database/sql"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestPGTap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("COMMIT した tx は、同じ番号の開始・文・結果・COMMIT として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			mark := env.tap.Mark()
			require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
				tx, _ := txpoc.TxFromContext(ctx)
				_, err := tx.ExecContext(ctx, "UPDATE observer_probe SET n = 11")
				return err
			}))

			w := env.tap.Since(mark)
			assert.Equal(t, []string{"txBegin", "sent", "result", "txCommit"}, eventKinds(w))
			for _, e := range w.Events {
				assert.Equal(t, w.Events[0].TxSeq, e.TxSeq)
				assert.NotZero(t, e.TxSeq)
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

			gate := env.tap.HoldCopy()
			mark := env.tap.Mark()
			done := make(chan error, 1)
			go func() { done <- copyProbe(ctx, conn, [][]any{{3, 30}, {4, 40}}) }()
			<-gate.Forwarded
			assert.NotContains(t, eventKinds(env.tap.Since(mark)), "copyDone")
			close(gate.Release)
			require.NoError(t, <-done)

			w := env.tap.Since(mark)
			kinds := eventKinds(w)
			assert.Equal(t, []string{"copyAccepted", "copyData", "copyDone"}, kinds[len(kinds)-3:])
			last := w.Events[len(w.Events)-1]
			require.NotNil(t, last.RowsAffected)
			assert.Equal(t, int64(2), *last.RowsAffected)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("準備で失敗した文も、送信と SQLSTATE を持つ結果として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1})
			mark := env.tap.Mark()
			_, err := env.sqlDB.ExecContext(context.Background(), "UPDATE no_such_table SET n = $1", 1)
			require.Error(t, err)

			w := env.tap.Since(mark)
			require.NotEmpty(t, w.Events)
			last := w.Events[len(w.Events)-1]
			assert.Equal(t, "result", last.Kind)
			assert.Equal(t, "42P01", last.SQLState)
		})

		t.Run("実行で失敗した文は、SQLSTATE を持つ結果として見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{maxConns: 1, ddl: []string{"observer.sql"}})
			mark := env.tap.Mark()
			_, err := env.sqlDB.ExecContext(context.Background(), "INSERT INTO observer_probe (id, n) VALUES ($1, $2)", 1, 1)
			require.Error(t, err)

			w := env.tap.Since(mark)
			last := w.Events[len(w.Events)-1]
			assert.Equal(t, []int{2}, w.Binds())
			assert.Equal(t, "23505", last.SQLState)
		})
	})
}

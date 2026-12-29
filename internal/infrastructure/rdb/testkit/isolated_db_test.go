package testkit

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/logging"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// システムカタログには DAO が無いため、SQL で読みます。
const (
	serialSequenceSchemaQuery = "SELECT relnamespace::regnamespace::text FROM pg_class WHERE oid = pg_get_serial_sequence($1, 'id')::regclass"
	idDefaultQuery            = `SELECT pg_get_expr(d.adbin, d.adrelid) FROM pg_attrdef AS d
		INNER JOIN pg_attribute AS a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
		WHERE d.adrelid = $1::regclass AND a.attname = 'id'`
)

type stubTracer struct {
	started []string
	ended   int
}

func (s *stubTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	s.started = append(s.started, data.SQL)
	return ctx
}

func (s *stubTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) { s.ended++ }

func queryStrings(ctx context.Context, t *testing.T, q driver.DBTX, sql string, args ...any) []string {
	t.Helper()
	rows, err := q.Query(ctx, sql, args...)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return got
}

func constraintNames(ctx context.Context, t *testing.T, q driver.DBTX, schema, table string) []string {
	t.Helper()
	return queryStrings(ctx, t, q,
		"SELECT conname::text FROM pg_constraint WHERE conrelid = $1::regclass ORDER BY conname",
		pgx.Identifier{schema, table}.Sanitize())
}

func schemaExists(t *testing.T, name string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, NewTestDB(t).QueryRow(context.Background(),
		"SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", name).Scan(&exists))
	return exists
}

func beginForTest(t *testing.T) pgx.Tx {
	t.Helper()
	tx, err := NewTestDB(t).Begin(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func execForTest(ctx context.Context, t *testing.T, q driver.DBTX, sql string) {
	t.Helper()
	_, err := q.Exec(ctx, sql)
	require.NoError(t, err)
}

func TestNewIsolatedSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("制約の名前も同じ、空の表を複製する", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()

			s := NewIsolatedSchema(t, "idempotency_keys", "outbox")

			db := NewTestDB(t)
			assert.Equal(t, []string{"idempotency_keys", "outbox"}, queryStrings(ctx, t, db,
				"SELECT tablename::text FROM pg_tables WHERE schemaname = $1 ORDER BY tablename", s.name))
			assert.Equal(t, constraintNames(ctx, t, db, "public", "idempotency_keys"),
				constraintNames(ctx, t, db, s.name, "idempotency_keys"))
			assert.Equal(t, constraintNames(ctx, t, db, "public", "outbox"),
				constraintNames(ctx, t, db, s.name, "outbox"))
			assert.Empty(t, queryStrings(ctx, t, db,
				"SELECT id::text FROM "+pgx.Identifier{s.name, "outbox"}.Sanitize()))
		})

		t.Run("ID を採番するシーケンスも専用スキーマに作り、UUID の既定値も写す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()

			s := NewIsolatedSchema(t, "idempotency_keys", "outbox")

			db := NewTestDB(t)
			outbox := pgx.Identifier{s.name, "outbox"}.Sanitize()
			assert.Equal(t, []string{s.name}, queryStrings(ctx, t, db, serialSequenceSchemaQuery, outbox))
			assert.Equal(t, []string{"1"}, queryStrings(ctx, t, db, "INSERT INTO "+outbox+
				" (aggregate_type, aggregate_id, event_type, payload, delivery_channel)"+
				" VALUES ('isolated', 'isolated', 'isolated.v1', '{}', 'http') RETURNING id::text"))

			want := queryStrings(ctx, t, db, idDefaultQuery, "public.idempotency_keys")
			require.NotEmpty(t, want)
			assert.Equal(t, want, queryStrings(ctx, t, db, idDefaultQuery, pgx.Identifier{s.name, "idempotency_keys"}.Sanitize()))
		})

		t.Run("テストが終わると、スキーマが消える", func(t *testing.T) {
			t.Parallel()

			var name string
			t.Run("作る", func(t *testing.T) { //nolint:paralleltest // 後始末が終わった後を、外側で確かめるため。
				name = NewIsolatedSchema(t, "outbox").name
				require.True(t, schemaExists(t, name))
			})

			assert.False(t, schemaExists(t, name))
		})

		t.Run("テストが終わっても、ほかの専用スキーマは消えない", func(t *testing.T) {
			t.Parallel()

			other := NewIsolatedSchema(t, "outbox").name
			var name string
			t.Run("作る", func(t *testing.T) { //nolint:paralleltest // 後始末が終わった後を、外側で確かめるため。
				name = NewIsolatedSchema(t, "outbox").name
			})

			assert.False(t, schemaExists(t, name))
			assert.True(t, schemaExists(t, other))
		})
	})
}

func TestIsolatedSchema_Name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作ったスキーマの名前を返す", func(t *testing.T) {
			t.Parallel()

			s := NewIsolatedSchema(t, "outbox")

			assert.True(t, schemaExists(t, s.Name()))
			assert.Equal(t, []string{"outbox"}, queryStrings(context.Background(), t, NewTestDB(t),
				"SELECT tablename::text FROM pg_tables WHERE schemaname = $1", s.Name()))
		})
	})
}

func TestIsolatedSchema_Open(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("専用スキーマの表だけに書き、文を接続の番号と一緒に記録する", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := NewIsolatedSchema(t, "realtime_stream_sequences")
			var got []StatementRecord
			db := s.Open(t, logging.NewTestLogger(t), func(r StatementRecord) { got = append(got, r) },
				func(l *config.Loader) { l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1 })

			tx, err := db.Begin(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
			_, err = tx.Exec(driver.WithQueryName(ctx, "test.insert"),
				"INSERT INTO realtime_stream_sequences (stream_id, last_sequence) VALUES ($1, 1)", s.name)
			require.NoError(t, err)
			require.NoError(t, tx.Commit(ctx))
			_, err = db.Exec(driver.WithQueryName(ctx, "test.broken"), "SELECT 1 / 0")
			require.Error(t, err)
			records := got

			var pid uint32
			require.NoError(t, db.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
			assert.Equal(t, []StatementRecord{
				{Name: "unknown", Status: "success", Operation: "begin", PID: pid},
				{Name: "test.insert", Status: "success", Operation: "insert", PID: pid},
				{Name: "unknown", Status: "success", Operation: "commit", PID: pid},
				{
					Name: "test.broken", Status: "error", ErrorClass: "unknown",
					Operation: "select", PID: pid,
				},
			}, records)

			assert.Equal(t, []string{s.name}, queryStrings(ctx, t, db, "SELECT stream_id FROM realtime_stream_sequences"))
			assert.Empty(t, queryStrings(ctx, t, NewTestDB(t),
				"SELECT stream_id FROM public.realtime_stream_sequences WHERE stream_id = $1", s.name))
		})
	})
}

func Test_statementObserver_Observe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションの制御の文も渡す", func(t *testing.T) {
			t.Parallel()
			var got []StatementRecord

			statementObserver(func(r StatementRecord) { got = append(got, r) }).Observe(
				context.WithValue(context.Background(), backendPIDKey{}, uint32(42)),
				driver.QueryAttrs{QueryName: "unknown", Operation: "rollback", Status: "error", ErrorClass: "timeout"},
			)

			assert.Equal(t, []StatementRecord{{
				Name: "unknown", Status: "error", ErrorClass: "timeout",
				Operation: "rollback", PID: 42,
			}}, got)
		})
	})
}

func Test_backendPIDTracer_TraceQueryStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続を作るときの検査の文は、始まりも終わりも渡さない", func(t *testing.T) {
			t.Parallel()
			inner := &stubTracer{}

			ctx := backendPIDTracer{inner: inner}.TraceQueryStart(
				context.Background(), nil, pgx.TraceQueryStartData{SQL: searchPathCheckSQL},
			)

			backendPIDTracer{inner: inner}.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})

			assert.Empty(t, inner.started)
			assert.Zero(t, inner.ended)
		})
	})
}

func Test_backendPIDTracer_TraceQueryEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文の終わりを、そのまま渡す", func(t *testing.T) {
			t.Parallel()
			inner := &stubTracer{}

			backendPIDTracer{inner: inner}.TraceQueryEnd(context.Background(), nil, pgx.TraceQueryEndData{})

			assert.Equal(t, 1, inner.ended)
		})
	})
}

func Test_createIsolatedSchema(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で失敗すると、スキーマも残らない", func(t *testing.T) {
			t.Parallel()
			const name = "txpoc_create_failure"

			err := createIsolatedSchema(context.Background(), NewTestDB(t), name, []string{"outbox", "no_such_table"})

			require.ErrorContains(t, err, "failed to copy table no_such_table")
			assert.False(t, schemaExists(t, name))
		})

		t.Run("同じ名前のスキーマが既にあれば失敗し、そのスキーマを残す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			db := NewTestDB(t)
			const name = "txpoc_create_twice"
			t.Cleanup(func() { require.NoError(t, dropIsolatedSchema(ctx, db, name)) })
			require.NoError(t, createIsolatedSchema(ctx, db, name, nil))

			err := createIsolatedSchema(ctx, db, name, nil)

			require.ErrorContains(t, err, "failed to create schema")
			assert.True(t, schemaExists(t, name))
		})
	})
}

func Test_beginSchemaChange(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("直列化を占有し、接続の期限を外す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()

			tx, err := beginSchemaChange(ctx, NewTestDB(t))

			require.NoError(t, err)
			t.Cleanup(func() { _ = tx.Rollback(ctx) })
			assert.Equal(t, []string{"0"}, queryStrings(ctx, t, tx, "SHOW statement_timeout"))
			assert.Equal(t, []string{"advisory"}, queryStrings(ctx, t, tx,
				"SELECT locktype FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory' AND granted"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限が切れていると、エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := beginSchemaChange(ctx, NewTestDB(t))

			require.ErrorIs(t, err, context.Canceled)
		})
	})
}

func Test_dropIsolatedSchema(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いスキーマを渡しても、エラーにならない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, dropIsolatedSchema(context.Background(), NewTestDB(t), "txpoc_drop_missing"))
		})

		t.Run("まだ commit していない作成を待ってから消す", func(t *testing.T) {
			t.Parallel()
			const name = "txpoc_drop_waits"
			ctx := context.Background()
			db := NewTestDB(t)
			creating, err := beginSchemaChange(ctx, db)
			require.NoError(t, err)
			t.Cleanup(func() { _ = creating.Rollback(ctx) })
			execForTest(ctx, t, creating, "CREATE SCHEMA "+name)

			short, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			require.ErrorIs(t, dropIsolatedSchema(short, db, name), context.DeadlineExceeded)

			require.NoError(t, creating.Commit(ctx))
			require.NoError(t, dropIsolatedSchema(ctx, db, name))
			assert.False(t, schemaExists(t, name))
		})
	})
}

func Test_copyTable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("付け直された名前と入れ替わる制約があっても、列の組が同じものの名前へ戻す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			tx := beginForTest(t)
			execForTest(ctx, t, tx, "CREATE SCHEMA txpoc_copy_table")
			execForTest(ctx, t, tx, `CREATE TABLE public.testkit_copy_source (
				a INT, b INT, CONSTRAINT testkit_copy_source_b_key UNIQUE (a),
				CONSTRAINT testkit_copy_source_a_key UNIQUE (b), CONSTRAINT both_columns UNIQUE (b, a))`)

			require.NoError(t, copyTable(ctx, tx, "txpoc_copy_table", "testkit_copy_source"))

			assert.Equal(t, []string{
				"both_columns: UNIQUE (b, a)", "testkit_copy_source_a_key: UNIQUE (b)", "testkit_copy_source_b_key: UNIQUE (a)",
			}, queryStrings(ctx, t, tx,
				`SELECT conname || ': ' || pg_get_constraintdef(oid) FROM pg_constraint
				WHERE conrelid = 'txpoc_copy_table.testkit_copy_source'::regclass ORDER BY conname`))
		})
	})
}

func Test_renameConstraint(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("制約の名前を変える", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			tx := beginForTest(t)
			execForTest(ctx, t, tx, "CREATE TABLE public.testkit_rename (a INT CONSTRAINT before_name UNIQUE)")

			require.NoError(t, renameConstraint(ctx, tx, "public.testkit_rename", "before_name", "after_name"))

			assert.Equal(t, []string{"after_name"}, constraintNames(ctx, t, tx, "public", "testkit_rename"))
		})
	})
}

func Test_copyForeignKeys(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複製した表どうしの外部キーだけを、複製への参照として、動作も含めて作る", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			tx := beginForTest(t)
			execForTest(ctx, t, tx, "CREATE SCHEMA txpoc_copy_fk")
			execForTest(ctx, t, tx, "CREATE TABLE public.testkit_fk_parent (id INT PRIMARY KEY)")
			execForTest(ctx, t, tx, "CREATE TABLE public.testkit_fk_outside (id INT PRIMARY KEY)")
			execForTest(ctx, t, tx, `CREATE TABLE public.testkit_fk_child (
				parent_id INT CONSTRAINT inside_key REFERENCES public.testkit_fk_parent (id) ON DELETE CASCADE,
				outside_id INT CONSTRAINT outside_key REFERENCES public.testkit_fk_outside (id))`)
			tables := []string{"testkit_fk_parent", "testkit_fk_child"}
			require.NoError(t, copyTable(ctx, tx, "txpoc_copy_fk", tables[0]))
			require.NoError(t, copyTable(ctx, tx, "txpoc_copy_fk", tables[1]))

			require.NoError(t, copyForeignKeys(ctx, tx, "txpoc_copy_fk", tables))

			assert.Equal(t, []string{"inside_key|txpoc_copy_fk|testkit_fk_parent|c"}, queryStrings(ctx, t, tx,
				`SELECT concat_ws('|', k.conname, n.nspname, r.relname, k.confdeltype)
				FROM pg_constraint k
				JOIN pg_class r ON r.oid = k.confrelid
				JOIN pg_namespace n ON n.oid = r.relnamespace
				WHERE k.contype = 'f' AND k.conrelid = 'txpoc_copy_fk.testkit_fk_child'::regclass`))
		})
	})
}

func Test_setSearchPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その tx の間だけ、検索経路を渡したスキーマだけにする", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			conn, err := NewTestDB(t).Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			require.NoError(t, conn.Raw(func(raw any) error {
				c, ok := raw.(*stdlib.Conn)
				require.True(t, ok)
				before := queryStrings(ctx, t, c.Conn(), "SHOW search_path")
				tx, err := c.Conn().Begin(ctx)
				require.NoError(t, err)

				require.NoError(t, setSearchPath(ctx, tx, "pg_catalog"))

				assert.Equal(t, []string{"pg_catalog"}, queryStrings(ctx, t, tx, "SHOW search_path"))
				require.NoError(t, tx.Commit(ctx))
				assert.Equal(t, before, queryStrings(ctx, t, c.Conn(), "SHOW search_path"))
				return nil
			}))
		})
	})
}

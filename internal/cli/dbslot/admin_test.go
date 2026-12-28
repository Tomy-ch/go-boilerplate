package dbslot

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 共有 DB（localhost:5432）へ実接続する。
// 台帳の記録は、無いデータベースへ向ける。本物に使い捨ての台帳を記録すると、全 checkout がスロットを取れなくなる。
func testAdmin() *PgxAdmin {
	a := NewPgxAdmin("localhost", 5432, "postgres", "postgres-password", "postgres")
	a.registryDB = "dbslot_it_use_test_registry_admin"

	return a
}

// testRegistryAdmin は、台帳の記録を、この試験だけの空のデータベースに置く PgxAdmin を返します。
// 接続には、そのデータベースだけに書ける使い捨てのロールを使います。
// 記録の操作が誤って本物のデータベースへつないでも、権限が無いので書き込めません。
func testRegistryAdmin(ctx context.Context, t *testing.T, purpose string) *PgxAdmin {
	t.Helper()

	name := testDBName(t, "registry_"+purpose)
	setup := testAdmin()
	drop := func() {
		dropTestDB(ctx, t, setup, name)
		_ = execMaintenance(ctx, setup, "DROP ROLE IF EXISTS "+pgx.Identifier{name}.Sanitize())
	}
	drop()
	t.Cleanup(drop)
	require.NoError(t, execMaintenance(ctx, setup,
		"CREATE ROLE "+pgx.Identifier{name}.Sanitize()+" LOGIN PASSWORD 'dbslot-it'"))
	require.NoError(t, setup.EnsureDatabase(ctx, name))
	require.NoError(t, execMaintenance(ctx, setup,
		"ALTER DATABASE "+pgx.Identifier{name}.Sanitize()+" OWNER TO "+pgx.Identifier{name}.Sanitize()))

	a := NewPgxAdmin("localhost", 5432, name, "dbslot-it", "dbslot_it_no_maintenance_db")
	a.registryDB = name
	requireNotRealRegistry(ctx, t, setup, a)

	return a
}

// requireNotRealRegistry は、a の記録の置き場所が本物でなく、a のロールが本物に書き込めないことを求めます。
func requireNotRealRegistry(ctx context.Context, t *testing.T, setup, a *PgxAdmin) {
	t.Helper()

	realDB := NewPgxAdmin("", 0, "", "", "").registryDB
	require.NotEqual(t, "postgres", a.registryDB)
	require.NotEqual(t, realDB, a.registryDB)

	conn, err := setup.connect(ctx, realDB)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()

	var writable bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT has_schema_privilege($1, 'public', 'CREATE')
		OR coalesce(has_table_privilege($1, to_regclass('public.gobp_db_slot_registry'), 'INSERT, UPDATE'), false)`,
		a.user).Scan(&writable))
	require.False(t, writable, "使い捨てのロールが、本物の記録の置き場所に書き込める")
}

// execMaintenance は、a の maintenance DB で sql を実行します。
func execMaintenance(ctx context.Context, a *PgxAdmin, sql string) error {
	conn, err := a.connect(ctx, a.maintenanceDB)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, sql)

	return err
}

// testDBName は、checkout ごとに違うデータベース名を返します。
// 途中で止めた試験の残りを次の実行が消せるよう、同じ checkout ではいつも同じ名前にします。
func testDBName(t *testing.T, purpose string) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	checkout := fnv.New128a()
	_, _ = checkout.Write([]byte(dir))

	return fmt.Sprintf("dbslot_it_%s_%x", purpose, checkout.Sum(nil))
}

func dropTestDB(ctx context.Context, t *testing.T, a *PgxAdmin, name string) {
	t.Helper()
	conn, err := a.connect(ctx, a.maintenanceDB)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(ctx) }()
	_, _ = conn.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name)
	_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
}

func countOf(values []string, want string) int {
	count := 0
	for _, value := range values {
		if value == want {
			count++
		}
	}

	return count
}

func TestPgxAdmin_connect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("maintenance DB へ接続できる", func(t *testing.T) {
			t.Parallel()

			a := testAdmin()
			conn, err := a.connect(context.Background(), a.maintenanceDB)
			require.NoError(t, err)
			_ = conn.Close(context.Background())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("到達不能なホストではエラーを返す", func(t *testing.T) {
			t.Parallel()

			a := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres")
			_, err := a.connect(context.Background(), a.maintenanceDB)
			require.Error(t, err)
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_connectRegistry(t *testing.T) {
	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("maintenance DB ではなく、台帳の記録を置くデータベースへつなぐ", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			ctx := context.Background()
			a := testRegistryAdmin(ctx, t, "connect")

			conn, err := a.connectRegistry(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()

			var connected string
			require.NoError(t, conn.QueryRow(ctx, "SELECT current_database()").Scan(&connected))
			assert.Equal(t, a.registryDB, connected)
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_EnsureDatabase(t *testing.T) {
	a := testAdmin()
	ctx := context.Background()
	name := testDBName(t, "ensure")
	dropTestDB(ctx, t, a, name)
	t.Cleanup(func() { dropTestDB(ctx, t, a, name) })

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("未作成なら作成し、既存なら冪等に成功する", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			require.NoError(t, a.EnsureDatabase(ctx, name))
			require.NoError(t, a.EnsureDatabase(ctx, name))

			conn, err := a.connect(ctx, a.maintenanceDB)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			var exists bool
			require.NoError(t, conn.QueryRow(ctx,
				"SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", name).Scan(&exists))
			assert.True(t, exists)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("接続不能ならエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			bad := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres")
			require.Error(t, bad.EnsureDatabase(ctx, name))
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_SetupDatabase(t *testing.T) {
	a := testAdmin()
	ctx := context.Background()
	name := testDBName(t, "setup")
	dropTestDB(ctx, t, a, name)
	t.Cleanup(func() { dropTestDB(ctx, t, a, name) })
	require.NoError(t, a.EnsureDatabase(ctx, name))

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("pg_trgm 拡張を設定する", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			require.NoError(t, a.SetupDatabase(ctx, name))

			conn, err := a.connect(ctx, name)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()

			var hasExt bool
			require.NoError(t, conn.QueryRow(ctx,
				"SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname='pg_trgm')").Scan(&hasExt))
			assert.True(t, hasExt)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("接続不能ならエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			bad := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres")
			require.Error(t, bad.SetupDatabase(ctx, name))
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_ActiveConnections(t *testing.T) {
	a := testAdmin()
	ctx := context.Background()
	name := testDBName(t, "conns")
	dropTestDB(ctx, t, a, name)
	t.Cleanup(func() { dropTestDB(ctx, t, a, name) })
	require.NoError(t, a.EnsureDatabase(ctx, name))

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("名前未指定は 0 を返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			n, err := a.ActiveConnections(ctx)
			require.NoError(t, err)
			assert.Equal(t, 0, n)
		})

		t.Run("接続が無ければ 0、繋げば 1 以上を返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			n0, err := a.ActiveConnections(ctx, name)
			require.NoError(t, err)
			assert.Equal(t, 0, n0)

			conn, err := a.connect(ctx, name)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			require.NoError(t, conn.Ping(ctx))

			n1, err := a.ActiveConnections(ctx, name)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, n1, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("接続不能ならエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			bad := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres")
			_, err := bad.ActiveConnections(ctx, name)
			require.Error(t, err)
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_ConnectedDatabases(t *testing.T) {
	a := testAdmin()
	ctx := context.Background()
	name := testDBName(t, "connected")
	dropTestDB(ctx, t, a, name)
	t.Cleanup(func() { dropTestDB(ctx, t, a, name) })
	// name を使い回すと、閉じた接続がサーバー側にしばらく残り得る。
	own := testDBName(t, "connected_self")
	dropTestDB(ctx, t, a, own)
	t.Cleanup(func() { dropTestDB(ctx, t, a, own) })

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("クライアントが接続している間だけ、その名前を 1 つ返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			require.NoError(t, a.EnsureDatabase(ctx, name))

			names, err := a.ConnectedDatabases(ctx)
			require.NoError(t, err)
			assert.NotContains(t, names, name)

			first, err := a.connect(ctx, name)
			require.NoError(t, err)
			defer func() { _ = first.Close(ctx) }()
			second, err := a.connect(ctx, name)
			require.NoError(t, err)
			defer func() { _ = second.Close(ctx) }()

			names, err = a.ConnectedDatabases(ctx)
			require.NoError(t, err)
			assert.Equal(t, 1, countOf(names, name))
		})

		t.Run("問い合わせ自身の接続は数えない", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			require.NoError(t, a.EnsureDatabase(ctx, own))

			names, err := NewPgxAdmin("localhost", 5432, "postgres", "postgres-password", own).ConnectedDatabases(ctx)
			require.NoError(t, err)
			assert.NotContains(t, names, own)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("接続不能ならエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			_, err := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres").ConnectedDatabases(ctx)
			require.Error(t, err)
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_RecordedRegistry(t *testing.T) {
	ctx := context.Background()

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("表が無ければ空を返し、表を作らない", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "read")

			got, err := a.RecordedRegistry(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)

			conn, err := a.connectRegistry(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			var tables int
			require.NoError(t, conn.QueryRow(ctx,
				"SELECT count(*) FROM pg_tables WHERE schemaname = 'public'").Scan(&tables))
			assert.Zero(t, tables)
		})

		t.Run("行が無ければ空を返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "empty")
			_, err := a.RecordRegistry(ctx, "/pool/a")
			require.NoError(t, err)
			conn, err := a.connectRegistry(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			_, err = conn.Exec(ctx, "DELETE FROM public.gobp_db_slot_registry")
			require.NoError(t, err)

			got, err := a.RecordedRegistry(ctx)

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("表が在るのに読めなければ、空ではなくエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "broken")
			conn, err := a.connectRegistry(ctx)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			_, err = conn.Exec(ctx, "CREATE TABLE public.gobp_db_slot_registry (other text)")
			require.NoError(t, err)

			_, err = a.RecordedRegistry(ctx)
			require.ErrorContains(t, err, "failed to read the registry record")
		})

		t.Run("接続不能なら、空ではなくエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			_, err := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres").RecordedRegistry(ctx)
			require.Error(t, err)
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_RecordRegistry(t *testing.T) {
	ctx := context.Background()

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("最初の 1 回だけを記録し、後の記録には先のものを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "record")

			first, err := a.RecordRegistry(ctx, "/pool/a")
			require.NoError(t, err)
			second, err := a.RecordRegistry(ctx, "/pool/b")
			require.NoError(t, err)
			read, err := a.RecordedRegistry(ctx)
			require.NoError(t, err)

			assert.Equal(t, []string{"/pool/a", "/pool/a", "/pool/a"}, []string{first, second, read})
		})

		t.Run("ほかの記録が終わるまで、表も作らずに待つ", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "race")
			holder, err := a.connectRegistry(ctx)
			require.NoError(t, err)
			defer func() { _ = holder.Close(ctx) }()
			_, err = holder.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(registryLockKey))
			require.NoError(t, err)

			recorded := make(chan error, 1)
			go func() {
				_, err := a.RecordRegistry(ctx, "/pool/a")
				recorded <- err
			}()

			waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			for waiting := false; !waiting; time.Sleep(20 * time.Millisecond) {
				// 何かを書いたトランザクションには backend_xid が付く。
				require.NoError(t, holder.QueryRow(waitCtx, `SELECT EXISTS (
					SELECT FROM pg_locks JOIN pg_stat_activity USING (pid)
					WHERE locktype = 'advisory' AND NOT granted AND objid::bigint = $1
					AND datname = current_database() AND backend_xid IS NULL
				)`, int64(registryLockKey)).Scan(&waiting))
			}

			_, err = holder.Exec(ctx, "SELECT pg_advisory_unlock($1)", int64(registryLockKey))
			require.NoError(t, err)
			require.NoError(t, <-recorded)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("空の置き場所は、記録が無い状態と区別できないため拒否する", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "blank")

			_, err := a.RecordRegistry(ctx, "")
			require.Error(t, err)

			got, err := a.RecordedRegistry(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("接続不能ならエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			_, err := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres").RecordRegistry(ctx, "/pool/a")
			require.Error(t, err)
		})
	})
}

//nolint:paralleltest // 実 DB 状態を作って検証するため並列化不可
func TestPgxAdmin_ReplaceRegistry(t *testing.T) {
	ctx := context.Background()

	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("記録が一致するときだけ替える", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			a := testRegistryAdmin(ctx, t, "replace")
			_, err := a.RecordRegistry(ctx, "/pool/a")
			require.NoError(t, err)

			replaced, err := a.ReplaceRegistry(ctx, "/pool/other", "/pool/b")
			require.NoError(t, err)
			assert.False(t, replaced)
			got, err := a.RecordedRegistry(ctx)
			require.NoError(t, err)
			assert.Equal(t, "/pool/a", got)

			replaced, err = a.ReplaceRegistry(ctx, "/pool/a", "/pool/b")
			require.NoError(t, err)
			assert.True(t, replaced)
			got, err = a.RecordedRegistry(ctx)
			require.NoError(t, err)
			assert.Equal(t, "/pool/b", got)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
		t.Run("表が無ければエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			_, err := testRegistryAdmin(ctx, t, "notable").ReplaceRegistry(ctx, "/pool/a", "/pool/b")
			require.Error(t, err)
		})

		t.Run("接続不能ならエラーを返す", func(t *testing.T) { //nolint:paralleltest // 実 DB 依存
			_, err := NewPgxAdmin("127.0.0.1", 1, "postgres", "x", "postgres").ReplaceRegistry(ctx, "/pool/a", "/pool/b")
			require.Error(t, err)
		})
	})
}

func TestNewPgxAdmin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した接続パラメータをそのまま保持した PgxAdmin を返す", func(t *testing.T) {
			t.Parallel()

			expected := &PgxAdmin{
				host: "db.example", port: 5433,
				user: "admin", password: "secret", maintenanceDB: "postgres", registryDB: "postgres",
			}

			assert.Equal(t, expected, NewPgxAdmin("db.example", 5433, "admin", "secret", "postgres"))
		})

		t.Run("maintenance DB を変えても、台帳の記録は postgres に置く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "postgres", NewPgxAdmin("db.example", 5433, "admin", "secret", "maint").registryDB)
		})
	})
}

func TestPgxAdmin_dsn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先データベース名を差し替えた DSN を組み立てる", func(t *testing.T) {
			t.Parallel()

			a := NewPgxAdmin("db.example", 5433, "admin", "secret", "postgres")

			assert.Equal(t, "postgres://admin:secret@db.example:5433/wt1_test?sslmode=disable", a.dsn("wt1_test"))
		})

		t.Run("IPv6 ホストはポートと区別できるよう括弧で囲む", func(t *testing.T) {
			t.Parallel()

			a := NewPgxAdmin("::1", 5433, "admin", "secret", "postgres")

			assert.Equal(t, "postgres://admin:secret@[::1]:5433/postgres?sslmode=disable", a.dsn("postgres"))
		})

		t.Run("予約文字を含むユーザー名・パスワード・DB 名が、読み戻しても変わらない", func(t *testing.T) {
			t.Parallel()

			a := NewPgxAdmin("db.invalid", 5433, "dummy:user@x", "dummy@:/?#%41 x", "postgres")

			parsed, err := pgconn.ParseConfig(a.dsn("/dummy?db #x"))
			require.NoError(t, err)

			assert.Equal(t, "db.invalid", parsed.Host)
			assert.Equal(t, uint16(5433), parsed.Port)
			assert.Equal(t, "dummy:user@x", parsed.User)
			assert.Equal(t, "dummy@:/?#%41 x", parsed.Password)
			assert.Equal(t, "/dummy?db #x", parsed.Database)
		})
	})
}

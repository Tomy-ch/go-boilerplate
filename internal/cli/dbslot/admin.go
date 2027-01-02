//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE
package dbslot

import (
	"context"
	"net"
	"net/url"
	"strconv"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
)

// registryLockKey は、台帳の記録を直列化する advisory lock のキーです。
const registryLockKey = 2_166_001

// DBAdmin は、共有 DB に対する管理操作を抽象化します。
type DBAdmin interface {
	// EnsureDatabase は、データベースが無ければ作成します（冪等）。
	EnsureDatabase(ctx context.Context, name string) error
	// SetupDatabase は、init スクリプトが local/test に施すのと同じ拡張を対象 DB に設定します。
	SetupDatabase(ctx context.Context, name string) error
	// ActiveConnections は、指定データベース群への稼働中接続数を返します。
	ActiveConnections(ctx context.Context, names ...string) (int, error)
	// ConnectedDatabases は、稼働中の接続があるデータベースの名前を返します。
	ConnectedDatabases(ctx context.Context) ([]string, error)
	// RecordedRegistry は、この PostgreSQL が受け付ける台帳の置き場所を返します。記録が無ければ空です。
	RecordedRegistry(ctx context.Context) (string, error)
	// RecordRegistry は、記録が無ければ dir を記録します。戻り値は、終わった時点で記録されている置き場所です。
	RecordRegistry(ctx context.Context, dir string) (string, error)
	// ReplaceRegistry は、記録が from のときだけ to に替えます（替えたら true）。
	ReplaceRegistry(ctx context.Context, from, to string) (bool, error)
}

// PgxAdmin は、pgx でホストから共有 DB へ接続する DBAdmin 実装です。
type PgxAdmin struct {
	host, user, password, maintenanceDB, registryDB string
	port                                            int
}

// NewPgxAdmin は PgxAdmin を生成します。
func NewPgxAdmin(host string, port int, user, password, maintenanceDB string) *PgxAdmin {
	return &PgxAdmin{
		host: host, port: port, user: user, password: password, maintenanceDB: maintenanceDB,
		// maintenanceDB に合わせると、GOBP_DB_POOL_PGMAINTDB の違う checkout が別の記録を見る。
		registryDB: "postgres",
	}
}

// EnsureDatabase は、対象 DB が無ければ CREATE DATABASE します。
func (a *PgxAdmin) EnsureDatabase(ctx context.Context, name string) error {
	conn, err := a.connect(ctx, a.maintenanceDB)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	var exists bool
	if err := conn.QueryRow(ctx,
		"SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", name).Scan(&exists); err != nil {
		return xerrors.Wrap(err, "failed to check database existence")
	}
	if exists {
		return nil
	}
	// CREATE DATABASE は識別子をパラメータ化できないため安全に引用する。
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return xerrors.Wrap(err, "failed to create database "+name)
	}
	return nil
}

// SetupDatabase は、対象 DB に pg_trgm 拡張を設定します
// （timezone を設定しない理由は README.md「DB admin」）。
func (a *PgxAdmin) SetupDatabase(ctx context.Context, name string) error {
	conn, err := a.connect(ctx, name)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	if _, err := conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm"); err != nil {
		return xerrors.Wrap(err, "failed to create extension on "+name)
	}
	return nil
}

// ActiveConnections は、指定 DB 群への稼働中接続数を返します（stale 回収前の破壊防止ガードに使用）。
func (a *PgxAdmin) ActiveConnections(ctx context.Context, names ...string) (int, error) {
	if len(names) == 0 {
		return 0, nil
	}
	conn, err := a.connect(ctx, a.maintenanceDB)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close(ctx) }()

	var count int
	if err := conn.QueryRow(ctx,
		"SELECT count(*) FROM pg_stat_activity WHERE datname = ANY($1)", names).Scan(&count); err != nil {
		return 0, xerrors.Wrap(err, "failed to count active connections")
	}
	return count, nil
}

// ConnectedDatabases は、クライアントが接続しているデータベースの名前を、重複を除いて返します。
// この問い合わせ自身の接続は数えません。
func (a *PgxAdmin) ConnectedDatabases(ctx context.Context) ([]string, error) {
	conn, err := a.connect(ctx, a.maintenanceDB)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(ctx) }()

	rows, err := conn.Query(ctx, `SELECT DISTINCT datname::text FROM pg_stat_activity
		WHERE datname IS NOT NULL AND backend_type = 'client backend' AND pid <> pg_backend_pid() ORDER BY 1`)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to list connected databases")
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to list connected databases")
	}

	return names, nil
}

// RecordedRegistry は、記録された台帳の置き場所を返します。表が無いときも、作らずに空を返します。
func (a *PgxAdmin) RecordedRegistry(ctx context.Context) (string, error) {
	conn, err := a.connectRegistry(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(ctx) }()

	var exists bool
	if err := conn.QueryRow(ctx,
		"SELECT to_regclass('public.gobp_db_slot_registry') IS NOT NULL").Scan(&exists); err != nil {
		return "", xerrors.Wrap(err, "failed to look up the registry record")
	}
	if !exists {
		return "", nil
	}

	var dir string
	err = conn.QueryRow(ctx, "SELECT dir FROM public.gobp_db_slot_registry").Scan(&dir)
	if xerrors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", xerrors.Wrap(err, "failed to read the registry record")
	}

	return dir, nil
}

// RecordRegistry は、記録が無ければ dir を記録し、終わった時点の記録を返します。
func (a *PgxAdmin) RecordRegistry(ctx context.Context, dir string) (string, error) {
	conn, err := a.connectRegistry(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(ctx) }()

	var recorded string
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// CREATE TABLE IF NOT EXISTS は、同時に走ると片方が一意制約の違反で失敗し得る。
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(registryLockKey)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.gobp_db_slot_registry (
			singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
			dir text NOT NULL CHECK (dir <> '')
		)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO public.gobp_db_slot_registry (dir) VALUES ($1) ON CONFLICT (singleton) DO NOTHING", dir); err != nil {
			return err
		}

		return tx.QueryRow(ctx, "SELECT dir FROM public.gobp_db_slot_registry").Scan(&recorded)
	})
	if err != nil {
		return "", xerrors.Wrap(err, "failed to record the registry")
	}

	return recorded, nil
}

// ReplaceRegistry は、比較と書き換えを 1 つの文で行います。
func (a *PgxAdmin) ReplaceRegistry(ctx context.Context, from, to string) (bool, error) {
	conn, err := a.connectRegistry(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close(ctx) }()

	tag, err := conn.Exec(ctx, "UPDATE public.gobp_db_slot_registry SET dir = $2 WHERE dir = $1", from, to)
	if err != nil {
		return false, xerrors.Wrap(err, "failed to replace the registry record")
	}

	return tag.RowsAffected() == 1, nil
}

func (a *PgxAdmin) dsn(dbName string) string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(a.user, a.password),
		Host:     net.JoinHostPort(a.host, strconv.Itoa(a.port)),
		Path:     "/" + dbName,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

// connectRegistry は、台帳の記録を置くデータベースへ接続します。
func (a *PgxAdmin) connectRegistry(ctx context.Context) (*pgx.Conn, error) {
	return a.connect(ctx, a.registryDB)
}

func (a *PgxAdmin) connect(ctx context.Context, dbName string) (*pgx.Conn, error) {
	conn, err := pgx.Connect(ctx, a.dsn(dbName))
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to connect to "+dbName)
	}
	return conn, nil
}

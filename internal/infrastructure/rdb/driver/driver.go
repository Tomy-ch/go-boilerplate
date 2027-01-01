//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package driver は、RDBの接続のための基盤的な機能を提供します。
package driver

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// DatabaseDriver は、PostgreSQL 接続プールに対するトランザクション開始・疎通確認・統計取得を含む
// DB アクセスの最上位インタフェースです。
type DatabaseDriver interface {
	DBTX

	Begin(ctx context.Context) (pgx.Tx, error)
	Conn(ctx context.Context) (*sql.Conn, error)
	GormPool() GormPool
	Ping(ctx context.Context) error
	Close() error
	Stats() *pgxpool.Stat
}

type dbDriver struct {
	pool     *pgxpool.Pool
	sqlDB    *sql.DB
	gormPool GormPool
}

// NewDB は Postgres のDB接続を初期化して返します（クエリトレーサーなし）。
func NewDB(
	dbCfg config.DatabaseConfig, osCfg config.OperatingSystemConfig, dbConnCfg config.DBConnectionConfig,
) (DatabaseDriver, error) {
	return newDB(dbCfg, osCfg, dbConnCfg, nil)
}

// NewTracedDB は、pgx クエリトレーサーを結線した Postgres のDB接続を初期化して返します。
func NewTracedDB(
	dbCfg config.DatabaseConfig,
	osCfg config.OperatingSystemConfig,
	dbConnCfg config.DBConnectionConfig,
	tracer pgx.QueryTracer,
) (DatabaseDriver, error) {
	return newDB(dbCfg, osCfg, dbConnCfg, tracer)
}

// newDB は、DB接続プールを初期化する共通処理です。tracer が非 nil の場合のみクエリ計装を結線します。
func newDB(
	dbCfg config.DatabaseConfig,
	osCfg config.OperatingSystemConfig,
	dbConnCfg config.DBConnectionConfig,
	tracer pgx.QueryTracer,
) (DatabaseDriver, error) {
	poolCfg, err := pgxpool.ParseConfig(DSNWithTimeZoneString(dbCfg, osCfg))
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to parse DB config")
	}

	return openPool(poolCfg, dbCfg, dbConnCfg, tracer)
}

func openPool(
	poolCfg *pgxpool.Config,
	dbCfg config.DatabaseConfig,
	dbConnCfg config.DBConnectionConfig,
	tracer pgx.QueryTracer,
) (DatabaseDriver, error) {
	poolCfg.MaxConns = dbConnCfg.MaxConns()
	poolCfg.MinConns = dbConnCfg.MinConns()
	poolCfg.MaxConnLifetime = dbConnCfg.MaxLifetime()
	poolCfg.MaxConnIdleTime = dbConnCfg.MaxIdleTime()

	// SQL 層の backstop。ctx を無視する runaway query / 長時間ロック待ちを Postgres 側で打ち切る。
	applyDBTimeouts(poolCfg, dbCfg.StatementTimeout(), dbCfg.LockTimeout())

	if dbCfg.ExplainEnabled() {
		if err := configureExplainPool(poolCfg, dbCfg.ExplainUntil(), dbCfg.SlowQueryWarnThreshold(), time.Now); err != nil {
			return nil, err
		}
	}

	if tracer != nil {
		poolCfg.ConnConfig.Tracer = tracer
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbCfg.PingTimeout())
	defer cancel()

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to create DB connection pool")
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, xerrors.Wrap(err, "failed to ping DB")
	}

	sqlDB := stdlib.OpenDBFromPool(pool)
	gormPool, err := openGorm(sqlDB)
	if err != nil {
		_ = sqlDB.Close()
		pool.Close()
		return nil, err
	}

	return &dbDriver{pool: pool, sqlDB: sqlDB, gormPool: gormPool}, nil
}

// applyDBTimeouts は、statement_timeout / lock_timeout を接続 RuntimeParams（ミリ秒）として設定します。
// 0 は送らず、データベースやロールの既定に任せます。全コネクションに適用されます。
func applyDBTimeouts(poolCfg *pgxpool.Config, statementTimeout, lockTimeout time.Duration) {
	if statementTimeout > 0 {
		poolCfg.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(statementTimeout.Milliseconds(), 10)
	}
	if lockTimeout > 0 {
		poolCfg.ConnConfig.RuntimeParams["lock_timeout"] = strconv.FormatInt(lockTimeout.Milliseconds(), 10)
	}
}

func (d *dbDriver) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return d.pool.Exec(ctx, sql, args...)
}

func (d *dbDriver) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return d.pool.Query(ctx, sql, args...)
}

func (d *dbDriver) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return d.pool.QueryRow(ctx, sql, args...)
}

func (d *dbDriver) Begin(ctx context.Context) (pgx.Tx, error) {
	return d.pool.Begin(ctx)
}

func (d *dbDriver) Conn(ctx context.Context) (*sql.Conn, error) {
	return d.sqlDB.Conn(ctx)
}

func (d *dbDriver) GormPool() GormPool {
	return d.gormPool
}

func (d *dbDriver) Ping(ctx context.Context) error {
	return d.pool.Ping(ctx)
}

// Close は、Conn の新しい貸し出しを止めてから、借りられている接続が戻るのを待って pool を閉じます。
func (d *dbDriver) Close() error {
	err := d.sqlDB.Close()
	d.pool.Close()
	return err
}

func (d *dbDriver) Stats() *pgxpool.Stat {
	return d.pool.Stat()
}

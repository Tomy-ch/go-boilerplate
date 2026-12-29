package driver

import (
	"context"
	"database/sql"
	"maps"
	"regexp"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

const maxIdentifierBytes = 63

// 測定用の構築経路が返すエラーです。
var (
	ErrUnsupportedDriver        = xerrors.New("unsupported database driver")
	ErrInvalidMeasurementSchema = xerrors.New("invalid measurement schema")
	ErrUnexpectedSearchPath     = xerrors.New("unexpected effective search path")
	ErrStatementLogDisabled     = xerrors.New("statement log settings are not effective")
)

var measurementSchemaPattern = regexp.MustCompile(`^isolated_[a-z0-9_]+$`)

// MeasurementOptions は、測定用の DB 接続の構成です。Schema は isolated_ で始まる英小文字・数字・下線で 63 バイト以下に限り、
// 接続の実効の検索経路はこの 1 要素に固定されます。RelayAddr が空でなければ接続先のホストとポートをそれに置き換えます。
type MeasurementOptions struct {
	Schema          string
	ApplicationName string
	RelayAddr       string
	Tracer          pgx.QueryTracer
	StatementLog    pgconn.NoticeHandler
}

// OpenSharedSQLDB は、d の pool を共有する *sql.DB を返します。返した *sql.DB を閉じても pool は閉じません。
// NewDB 系で作った DatabaseDriver 以外には ErrUnsupportedDriver を返します。
func OpenSharedSQLDB(d DatabaseDriver) (*sql.DB, error) {
	dd, ok := d.(*dbDriver)
	if !ok {
		return nil, ErrUnsupportedDriver
	}
	return stdlib.OpenDBFromPool(dd.pool), nil
}

// NewMeasuredDB は、測定用の DB 接続を作ります。新しい接続の実効の検索経路が opts.Schema の 1 要素と
// 一致しなければ、その接続を pool に入れずに拒みます。
func NewMeasuredDB(
	dbCfg config.DatabaseConfig,
	osCfg config.OperatingSystemConfig,
	dbConnCfg config.DBConnectionConfig,
	opts MeasurementOptions,
) (DatabaseDriver, error) {
	poolCfg, err := measuredPoolConfig(dbCfg, osCfg, opts)
	if err != nil {
		return nil, err
	}
	return openPool(poolCfg, dbCfg, dbConnCfg, opts.Tracer)
}

func measuredPoolConfig(
	dbCfg config.DatabaseConfig, osCfg config.OperatingSystemConfig, opts MeasurementOptions,
) (*pgxpool.Config, error) {
	if err := validateMeasurementSchema(opts.Schema); err != nil {
		return nil, err
	}

	u := DSNWithTimeZone(dbCfg, osCfg)
	if opts.RelayAddr != "" {
		u.Host = opts.RelayAddr
	}

	poolCfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to parse DB config")
	}

	poolCfg.ConnConfig.RuntimeParams["search_path"] = opts.Schema
	if opts.ApplicationName != "" {
		poolCfg.ConnConfig.RuntimeParams["application_name"] = opts.ApplicationName
	}
	poolCfg.AfterConnect = verifySearchPath(opts.Schema)
	if opts.StatementLog != nil {
		enableStatementLog(poolCfg, opts.StatementLog)
	}

	return poolCfg, nil
}

func validateMeasurementSchema(schema string) error {
	if len(schema) > maxIdentifierBytes || !measurementSchemaPattern.MatchString(schema) {
		return xerrors.Wrap(ErrInvalidMeasurementSchema, schema)
	}
	return nil
}

func verifySearchPath(schema string) func(context.Context, *pgx.Conn) error {
	return func(ctx context.Context, conn *pgx.Conn) error {
		var schemas []string
		if err := conn.QueryRow(ctx, "SELECT current_schemas(false)").Scan(&schemas); err != nil {
			return xerrors.Wrap(err, "failed to read effective search path")
		}
		if len(schemas) != 1 || schemas[0] != schema {
			return xerrors.Wrap(ErrUnexpectedSearchPath, schema)
		}
		return nil
	}
}

func statementLogParams() map[string]string {
	return map[string]string{
		"log_statement":                     "all",
		"client_min_messages":               "log",
		"log_parameter_max_length":          "0",
		"log_parameter_max_length_on_error": "0",
		"log_min_messages":                  "fatal",
		"log_min_error_statement":           "panic",
	}
}

func enableStatementLog(poolCfg *pgxpool.Config, handler pgconn.NoticeHandler) {
	maps.Copy(poolCfg.ConnConfig.RuntimeParams, statementLogParams())
	poolCfg.ConnConfig.OnNotice = handler

	previous := poolCfg.AfterConnect
	poolCfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if err := previous(ctx, conn); err != nil {
			return err
		}
		return verifyStatementLog(ctx, conn)
	}
}

func verifyStatementLog(ctx context.Context, conn *pgx.Conn) error {
	want := statementLogParams()
	rows, err := conn.Query(ctx, "SELECT name, setting FROM pg_settings WHERE name LIKE 'log%' OR name = 'client_min_messages'")
	if err != nil {
		return xerrors.Wrap(err, "failed to read statement log settings")
	}

	var name, setting string
	_, err = pgx.ForEachRow(rows, []any{&name, &setting}, func() error {
		if want[name] == setting {
			delete(want, name)
		}
		return nil
	})
	if err != nil {
		return xerrors.Wrap(err, "failed to read statement log settings")
	}
	if len(want) != 0 {
		return ErrStatementLogDisabled
	}
	return nil
}

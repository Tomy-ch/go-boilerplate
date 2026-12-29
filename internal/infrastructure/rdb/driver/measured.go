package driver

import (
	"context"
	"regexp"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxIdentifierBytes = 63

// 測定用の構築経路が返すエラーです。
var (
	ErrInvalidMeasurementSchema = xerrors.New("invalid measurement schema")
	ErrUnexpectedSearchPath     = xerrors.New("unexpected effective search path")
)

var measurementSchemaPattern = regexp.MustCompile(`^isolated_[a-z0-9_]+$`)

// MeasurementOptions は、測定用の DB 接続の構成です。Schema は isolated_ で始まる英小文字・数字・下線で 63 バイト以下に限り、
// 接続の実効の検索経路はこの 1 要素に固定されます。
type MeasurementOptions struct {
	Schema          string
	ApplicationName string
	Tracer          pgx.QueryTracer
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

	poolCfg, err := pgxpool.ParseConfig(DSNWithTimeZoneString(dbCfg, osCfg))
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to parse DB config")
	}

	poolCfg.ConnConfig.RuntimeParams["search_path"] = opts.Schema
	if opts.ApplicationName != "" {
		poolCfg.ConnConfig.RuntimeParams["application_name"] = opts.ApplicationName
	}
	poolCfg.AfterConnect = verifySearchPath(opts.Schema)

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

package driver

import (
	"context"
	"strconv"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	explainDurationParam = "auto_explain.log_min_duration"
	explainConnectionKey = "driver.explain_enabled"
)

var errAutoExplainNotLoaded = xerrors.New("DB_EXPLAIN_ENABLED requires auto_explain to be preloaded")

func configureExplainPool(
	poolCfg *pgxpool.Config, deadline string, slowThreshold time.Duration, now func() time.Time,
) error {
	var until time.Time
	if deadline != "" {
		parsed, err := time.Parse(time.RFC3339, deadline)
		if err != nil {
			return xerrors.Wrap(err, "invalid DB_EXPLAIN_UNTIL")
		}
		start := now()
		// 起動後の壁時計の補正で期限が動かないよう、単調時計を持つ起動時刻を基準にする。
		until = start.Add(parsed.Sub(start))
	}

	poolCfg.BeforeConnect = func(_ context.Context, cfg *pgx.ConnConfig) error {
		if until.IsZero() || now().Before(until) {
			applyExplainSettings(cfg, until, slowThreshold)
		}
		return nil
	}
	afterConnect := poolCfg.AfterConnect
	poolCfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if afterConnect != nil {
			if err := afterConnect(ctx, conn); err != nil {
				return err
			}
		}
		if _, ok := conn.Config().RuntimeParams[explainDurationParam]; !ok {
			return nil
		}
		const query = "SELECT EXISTS (SELECT FROM pg_catalog.pg_settings WHERE name = 'auto_explain.log_min_duration')"
		var loaded bool
		if err := conn.QueryRow(ctx, query).Scan(&loaded); err != nil || !loaded {
			return xerrors.Join(errAutoExplainNotLoaded, err)
		}
		conn.PgConn().CustomData()[explainConnectionKey] = true
		return nil
	}
	if !until.IsZero() {
		poolCfg.PrepareConn = func(_ context.Context, conn *pgx.Conn) (bool, error) {
			return conn.PgConn().CustomData()[explainConnectionKey] != true || now().Before(until), nil
		}
	}
	return nil
}

func applyExplainSettings(cfg *pgx.ConnConfig, until time.Time, slowThreshold time.Duration) {
	params := cfg.RuntimeParams
	params[explainDurationParam] = "0"
	if !until.IsZero() {
		params[explainDurationParam] = strconv.FormatInt(slowThreshold.Milliseconds(), 10)
		params["auto_explain.log_timing"] = "off"
	}
	params["auto_explain.log_analyze"] = "on"
	params["auto_explain.log_buffers"] = "on"
	params["auto_explain.log_parameter_max_length"] = "0"
	params["auto_explain.log_format"] = "json"
	params["auto_explain.log_level"] = "log"
}

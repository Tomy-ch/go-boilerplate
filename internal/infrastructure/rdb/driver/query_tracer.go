package driver

import (
	"context"
	"database/sql"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	queryTracerLayer = "infrastructure"
	queryTracerPkg   = "driver"
)

// queryLogKey は、クエリ開始情報を context に伝搬するためのキーです。
type queryLogKey struct{}

// queryLogData は、クエリ終了時のログ出力に必要な開始時点の情報です。
type queryLogData struct {
	sql          string
	args         []any
	start        time.Time
	parentSpanID string
	backendPID   uint32
}

// queryTracer は、span(otelpgx) に加え、正常終了(Info)・スロー(Warn)・エラー(Error)のログを
// 付加する pgx.QueryTracer の実装です。
type queryTracer struct {
	*otelpgx.Tracer

	logger        logging.Logger
	lf            logging.LogFieldBuilder
	recorder      QueryRecorder
	maskArgs      bool
	slowThreshold time.Duration
}

// NewQueryTracer は、span(otelpgx)・クエリログ(終了/スロー/エラー)・クエリメトリクス記録を行う pgx.QueryTracer を生成します。
func NewQueryTracer(
	dbCfg config.DatabaseConfig,
	obsCfg config.ObservabilityConfig,
	tracer *otelpgx.Tracer,
	recorder QueryRecorder,
	logger logging.Logger,
	lf logging.LogFieldBuilder,
) pgx.QueryTracer {
	return &queryTracer{
		Tracer:        tracer,
		logger:        logger.Named(queryTracerLayer),
		lf:            lf,
		recorder:      recorder,
		maskArgs:      obsCfg.MaskedDBQueryArgs(),
		slowThreshold: dbCfg.SlowQueryWarnThreshold(),
	}
}

// TraceQueryStart は、クエリ開始の span を開始し、新しい Context を返します。
func (t *queryTracer) TraceQueryStart(
	ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData,
) context.Context {
	parentSpanID := observability.SpanIDFromContext(ctx)
	ctx = t.Tracer.TraceQueryStart(ctx, conn, data)
	var backendPID uint32
	if conn != nil && conn.PgConn().CustomData()[explainConnectionKey] == true {
		backendPID = conn.PgConn().PID()
	}
	return context.WithValue(ctx, queryLogKey{}, queryLogData{
		sql:          data.SQL,
		args:         withoutResultFormats(data.Args),
		start:        time.Now(),
		parentSpanID: parentSpanID,
		backendPID:   backendPID,
	})
}

// TraceQueryEnd は、span を終了し、正常終了(Info)・スロー(Warn)・エラー(Error)のログを出力します。
func (t *queryTracer) TraceQueryEnd(
	ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData,
) {
	err := timeoutCause(ctx, data.Err)
	data.Err = pgerror.SafeError(err)
	t.Tracer.TraceQueryEnd(ctx, conn, data)

	ld, ok := ctx.Value(queryLogKey{}).(queryLogData)
	if !ok {
		return
	}
	duration := time.Since(ld.start)

	t.recordQueryMetric(ctx, ld.sql, duration, err)

	switch {
	case err != nil:
		t.logger.Error(ctx, "DB query failed", t.endFields(ld, duration, data.Err)...)
	case t.slowThreshold > 0 && duration > t.slowThreshold:
		t.logger.Warn(ctx, "DB slow query", t.endFields(ld, duration, nil)...)
	default:
		t.logger.Info(ctx, "DB query completed", t.endFields(ld, duration, nil)...)
	}
}

// withoutResultFormats は、database/sql を通る問い合わせで stdlib が引数の先頭に付ける、結果の形式の指定を除きます。
func withoutResultFormats(args []any) []any {
	if len(args) == 0 {
		return args
	}
	if _, ok := args[0].(pgx.QueryResultFormatsByOID); ok {
		return args[1:]
	}
	return args
}

// timeoutCause は、errTxTimeout を理由に取り消された ctx での取り消しのエラーを、期限切れのエラーに直します。
// database/sql が先に tx を終えたときの sql.ErrTxDone も、同じ取り消しの結果です。
func timeoutCause(ctx context.Context, err error) error {
	canceled := xerrors.Is(err, context.Canceled) || xerrors.Is(err, sql.ErrTxDone)
	if canceled && xerrors.Is(context.Cause(ctx), errTxTimeout) {
		return xerrors.Wrap(context.DeadlineExceeded, "timeout")
	}
	return err
}

// TracePrepareEnd は、Prepare のエラーの文を替えて、span に記録します。
func (t *queryTracer) TracePrepareEnd(ctx context.Context, conn *pgx.Conn, data pgx.TracePrepareEndData) {
	data.Err = pgerror.SafeError(data.Err)
	t.Tracer.TracePrepareEnd(ctx, conn, data)
}

// TraceConnectEnd は、接続のエラーの文を替えて、span に記録します。
func (t *queryTracer) TraceConnectEnd(ctx context.Context, data pgx.TraceConnectEndData) {
	data.Err = pgerror.SafeError(data.Err)
	t.Tracer.TraceConnectEnd(ctx, data)
}

// TraceBatchQuery は、バッチの中の 1 件のエラーの文を替えて、span に記録します。
func (t *queryTracer) TraceBatchQuery(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchQueryData) {
	data.Err = pgerror.SafeError(data.Err)
	t.Tracer.TraceBatchQuery(ctx, conn, data)
}

// TraceBatchEnd は、バッチのエラーの文を替えて、span に記録します。
func (t *queryTracer) TraceBatchEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchEndData) {
	data.Err = pgerror.SafeError(data.Err)
	t.Tracer.TraceBatchEnd(ctx, conn, data)
}

// TraceCopyFromEnd は、COPY のエラーの文を替えて、span に記録します。
func (t *queryTracer) TraceCopyFromEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceCopyFromEndData) {
	data.Err = pgerror.SafeError(data.Err)
	t.Tracer.TraceCopyFromEnd(ctx, conn, data)
}

// TraceAcquireEnd は、接続の取得のエラーの文を替えて、span に記録します。
func (t *queryTracer) TraceAcquireEnd(ctx context.Context, pool *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	data.Err = pgerror.SafeError(data.Err)
	t.Tracer.TraceAcquireEnd(ctx, pool, data)
}

// recordQueryMetric は、recorder が設定されている場合にクエリメトリクスを記録します。
func (t *queryTracer) recordQueryMetric(ctx context.Context, sql string, duration time.Duration, err error) {
	if t.recorder == nil {
		return
	}
	t.recorder.Observe(ctx, buildQueryAttrs(ctx, sql, duration, err))
}

func (t *queryTracer) endFields(
	ld queryLogData, duration time.Duration, err error,
) []*logging.Field {
	args := ld.args
	if t.maskArgs {
		args = nil
	}

	fields := t.lf.BuildSQLEndFields(logging.SQLFieldsEndInput{
		Layer:        queryTracerLayer,
		PkgName:      queryTracerPkg,
		EventAt:      time.Now(),
		Latency:      duration,
		Query:        ld.sql,
		Args:         args,
		Err:          err,
		ParentSpanID: ld.parentSpanID,
	})
	if ld.backendPID != 0 {
		fields = append(fields, logging.Int("db_backend_pid", int(ld.backendPID)))
	}
	return fields
}

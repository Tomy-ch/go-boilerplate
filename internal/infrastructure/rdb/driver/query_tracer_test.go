package driver

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/observability/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"
)

const (
	valueForTest      = "valuemark"
	safeTextForTest   = "ERROR (SQLSTATE 22P02)"
	safeStatusForTest = `status=Error:"` + safeTextForTest + `"`
)

var (
	errQueryForTest       = xerrors.New("query failed for test")
	errValueForTest error = &pgconn.PgError{Severity: "ERROR", Code: "22P02", Message: valueForTest, Detail: valueForTest}
)

type fakeQueryRecorder struct {
	observed []QueryAttrs
}

func (f *fakeQueryRecorder) Observe(_ context.Context, attrs QueryAttrs) {
	f.observed = append(f.observed, attrs)
}

func newTestQueryTracer(t *testing.T) (*queryTracer, *mock_logging.MockLogger) {
	t.Helper()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	obsCfg := config.NewObservabilityConfig(cfg)

	ctrl := gomock.NewController(t)
	mockLogger := mock_logging.NewMockLogger(ctrl)
	mockLogger.EXPECT().Named(gomock.Any()).Return(mockLogger).AnyTimes()

	lf := logging.NewTestLogFieldBuilder(t)

	qt, ok := NewQueryTracer(dbCfg, obsCfg, otelpgx.NewTracer(), nil, mockLogger, lf).(*queryTracer)
	require.True(t, ok)
	return qt, mockLogger
}

func newObservedQueryTracer(t *testing.T, logger logging.Logger, opts ...otelpgx.Option) *queryTracer {
	t.Helper()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	obsCfg := config.NewObservabilityConfig(cfg)

	lf := logging.NewTestLogFieldBuilder(t)

	qt, ok := NewQueryTracer(dbCfg, obsCfg, otelpgx.NewTracer(opts...), nil, logger, lf).(*queryTracer)
	require.True(t, ok)
	return qt
}

func TestNewQueryTracer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定値を反映した queryTracer を返す", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			dbCfg := config.NewDatabaseConfig(cfg)
			obsCfg := config.NewObservabilityConfig(cfg)

			ctrl := gomock.NewController(t)
			mockLogger := mock_logging.NewMockLogger(ctrl)
			mockLogger.EXPECT().Named(gomock.Any()).Return(mockLogger).AnyTimes()
			lf := logging.NewTestLogFieldBuilder(t)

			// recorder=nil 時（メトリクス記録なし）の動作を検証する。
			qt, ok := NewQueryTracer(dbCfg, obsCfg, otelpgx.NewTracer(), nil, mockLogger, lf).(*queryTracer)
			require.True(t, ok)
			assert.NotNil(t, qt.Tracer)
			assert.Nil(t, qt.recorder)
			assert.Equal(t, obsCfg.MaskedDBQueryArgs(), qt.maskArgs)
			assert.Equal(t, dbCfg.SlowQueryWarnThreshold(), qt.slowThreshold)
		})
	})
}

func Test_queryTracer_TraceQueryEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始情報が無い場合はログを出さずに終了する", func(t *testing.T) {
			t.Parallel()

			qt, _ := newTestQueryTracer(t)
			// queryLogKey を含まない context では Error/Warn は呼ばれない（mock 未設定で検知）。
			qt.TraceQueryEnd(context.Background(), nil, pgx.TraceQueryEndData{})
		})

		t.Run("正常終了時は Info ログを出す", func(t *testing.T) {
			t.Parallel()

			qt, mockLogger := newTestQueryTracer(t)
			qt.slowThreshold = time.Second
			mockLogger.EXPECT().Info(gomock.Any(), "DB query completed", gomock.Any()).Times(1)

			ctx := context.WithValue(context.Background(), queryLogKey{}, queryLogData{
				sql:   "SELECT 1",
				start: time.Now(),
			})
			qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
		})

		t.Run("正常終了ログに latency_ms と query フィールドが乗る", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			qt := newObservedQueryTracer(t, logger)
			qt.slowThreshold = time.Second

			ctx := context.WithValue(context.Background(), queryLogKey{}, queryLogData{
				sql:   "SELECT 1",
				start: time.Now(),
			})
			qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})

			entries := observed.FilterMessage("DB query completed").All()
			require.Len(t, entries, 1)

			ctxMap := entries[0].ContextMap()
			assert.Contains(t, ctxMap, logging.LatencyKey)
			assert.Equal(t, "SELECT 1", ctxMap[logging.RawQueryKey])
			// parentSpanID 未設定（空）なので parent_span_id は出力されない。
			assert.NotContains(t, ctxMap, logging.ParentSpanIDKey)
		})

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
				qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: errValueForTest})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})

		t.Run("行なしは span の失敗にしない", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
				qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: pgx.ErrNoRows})
			})

			assert.NotContains(t, spans, "status=Error")
			assert.NotContains(t, spans, "exception")
		})

		t.Run("成功のメトリクスは元のエラーの分類になる", func(t *testing.T) {
			t.Parallel()
			assertQueryMetrics(t, nil, statusSuccess, "")
		})

		t.Run("pgx の行なしのメトリクスは元のエラーの分類になる", func(t *testing.T) {
			t.Parallel()
			assertQueryMetrics(t, pgx.ErrNoRows, statusSuccess, "")
		})

		t.Run("database/sql の行なしのメトリクスは元のエラーの分類になる", func(t *testing.T) {
			t.Parallel()
			assertQueryMetrics(t, sql.ErrNoRows, statusError, errorClassUnknown)
		})

		t.Run("取り消しのメトリクスは元のエラーの分類になる", func(t *testing.T) {
			t.Parallel()
			assertQueryMetrics(t, context.Canceled, statusError, errorClassUnknown)
		})

		t.Run("期限切れのメトリクスは元のエラーの分類になる", func(t *testing.T) {
			t.Parallel()
			assertQueryMetrics(t, context.DeadlineExceeded, statusError, errorClassTimeout)
		})

		t.Run("PostgreSQL のエラーのメトリクスは元のエラーの分類になる", func(t *testing.T) {
			t.Parallel()
			assertQueryMetrics(t, errValueForTest, statusError, errorClassUnknown)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラー時は Error ログを出す", func(t *testing.T) {
			t.Parallel()

			qt, mockLogger := newTestQueryTracer(t)
			mockLogger.EXPECT().Error(gomock.Any(), "DB query failed", gomock.Any()).Times(1)

			ctx := context.WithValue(context.Background(), queryLogKey{}, queryLogData{
				sql:   "SELECT 1",
				start: time.Now(),
			})
			qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: errQueryForTest})
		})

		t.Run("エラーログに internal_error と latency_ms フィールドが乗る", func(t *testing.T) {
			t.Parallel()

			logger, observed := logging.NewObservedTestLogger(t)
			qt := newObservedQueryTracer(t, logger)

			ctx := context.WithValue(context.Background(), queryLogKey{}, queryLogData{
				sql:   "SELECT 1",
				start: time.Now(),
			})
			qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: errValueForTest})

			entries := observed.FilterMessage("DB query failed").All()
			require.Len(t, entries, 1)

			ctxMap := entries[0].ContextMap()
			assert.NotEmpty(t, ctxMap)
			assert.Equal(t, safeTextForTest, ctxMap[logging.InternalErrorKey])
			assert.Contains(t, ctxMap, logging.LatencyKey)
		})

		t.Run("スロークエリ時は Warn ログを出す", func(t *testing.T) {
			t.Parallel()

			qt, mockLogger := newTestQueryTracer(t)
			qt.slowThreshold = time.Millisecond
			mockLogger.EXPECT().Warn(gomock.Any(), "DB slow query", gomock.Any()).Times(1)

			ctx := context.WithValue(context.Background(), queryLogKey{}, queryLogData{
				sql:   "SELECT 1",
				start: time.Now().Add(-time.Hour),
			})
			qt.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
		})
	})
}

// assertQueryMetrics は、failure で終わった問い合わせの otelpgx のメトリクスが、otelpgx に直接渡したときと同じで、
// QueryRecorder の分類が status と errorClass になることを確かめます。
func assertQueryMetrics(t *testing.T, failure error, status, errorClass string) {
	t.Helper()

	want, got := testkit.NewMetricRecorder(t), testkit.NewMetricRecorder(t)
	plain := otelpgx.NewTracer(otelpgx.WithMeterProvider(want.MeterProvider()))
	qt := newObservedQueryTracer(t, logging.NewTestLogger(t), otelpgx.WithMeterProvider(got.MeterProvider()))
	recorder := &fakeQueryRecorder{}
	qt.recorder = recorder
	start, end := pgx.TraceQueryStartData{SQL: "SELECT 1"}, pgx.TraceQueryEndData{Err: failure}

	plain.TraceQueryEnd(plain.TraceQueryStart(context.Background(), nil, start), nil, end)
	qt.TraceQueryEnd(qt.TraceQueryStart(context.Background(), nil, start), nil, end)

	assert.Equal(t, want.Render(t, "db.client.operation.duration"), got.Render(t, "db.client.operation.duration"))
	require.Len(t, recorder.observed, 1)
	assert.Equal(t, status, recorder.observed[0].Status)
	assert.Equal(t, errorClass, recorder.observed[0].ErrorClass)
}

// recordFailure は、end が記録した span の描画を返します。end が始めた span がすべて終わっていることも確かめます。
func recordFailure(t *testing.T, end func(ctx context.Context, qt *queryTracer)) string {
	t.Helper()

	spans := testkit.NewSpanRecorder(t)
	qt := newObservedQueryTracer(t, logging.NewTestLogger(t), otelpgx.WithTracerProvider(spans.TracerProvider()))
	ctx, endParent := spans.StartSpan(context.Background(), "request")
	end(ctx, qt)
	endParent()

	rendered := spans.Render()
	assert.NotContains(t, rendered, " unfinished")

	return rendered
}

func Test_queryTracer_TracePrepareEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TracePrepareStart(ctx, nil, pgx.TracePrepareStartData{})
				qt.TracePrepareEnd(ctx, nil, pgx.TracePrepareEndData{Err: errValueForTest})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})
	})
}

func Test_queryTracer_TraceConnectEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceConnectStart(ctx, pgx.TraceConnectStartData{})
				qt.TraceConnectEnd(ctx, pgx.TraceConnectEndData{Err: errValueForTest})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})
	})
}

func Test_queryTracer_TraceBatchQuery(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: &pgx.Batch{}})
				qt.TraceBatchQuery(ctx, nil, pgx.TraceBatchQueryData{Err: errValueForTest})
				qt.TraceBatchEnd(ctx, nil, pgx.TraceBatchEndData{})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})
	})
}

func Test_queryTracer_TraceBatchEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: &pgx.Batch{}})
				qt.TraceBatchEnd(ctx, nil, pgx.TraceBatchEndData{Err: errValueForTest})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})
	})
}

func Test_queryTracer_TraceCopyFromEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceCopyFromStart(ctx, nil, pgx.TraceCopyFromStartData{})
				qt.TraceCopyFromEnd(ctx, nil, pgx.TraceCopyFromEndData{Err: errValueForTest})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})
	})
}

func Test_queryTracer_TraceAcquireEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文を替えて span に記録する", func(t *testing.T) {
			t.Parallel()

			spans := recordFailure(t, func(ctx context.Context, qt *queryTracer) {
				ctx = qt.TraceAcquireStart(ctx, nil, pgxpool.TraceAcquireStartData{})
				qt.TraceAcquireEnd(ctx, nil, pgxpool.TraceAcquireEndData{Err: errValueForTest})
			})

			assert.Contains(t, spans, safeStatusForTest)
			assert.NotContains(t, spans, valueForTest)
		})
	})
}

func Test_queryTracer_TraceQueryStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始時のspanIDがparentSpanIDとして終了処理経路まで引き継がれる", func(t *testing.T) {
			t.Parallel()

			ctx, end := observability.NewStubSpanContext(t)
			defer end()

			require.True(t, testkit.SpanStateOf(ctx).Valid)
			_, wantSpanID := testkit.SpanIDsOf(ctx)

			qt, mockLogger := newTestQueryTracer(t)
			qt.slowThreshold = 0
			mockLogger.EXPECT().Info(gomock.Any(), "DB query completed", gomock.Any()).Times(1)

			// TraceQueryStart が開始時点の spanID を queryLogData.parentSpanID に取り込む。
			startedCtx := qt.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})

			ld, ok := startedCtx.Value(queryLogKey{}).(queryLogData)
			require.True(t, ok)
			assert.Equal(t, wantSpanID, ld.parentSpanID)

			// 手組みの context を使わず TraceQueryStart の出力 context をそのまま
			// TraceQueryEnd へ渡し、parentSpanID が終了処理経路へ引き継がれることを確認する。
			qt.TraceQueryEnd(startedCtx, nil, pgx.TraceQueryEndData{})
		})

		t.Run("正常終了ログの parent_span_id は、SQL の span でなくその親を指す", func(t *testing.T) {
			t.Parallel()

			ctx, end := observability.NewStubSpanContext(t)
			defer end()

			require.True(t, testkit.SpanStateOf(ctx).Valid)
			_, parentSpanID := testkit.SpanIDsOf(ctx)

			logger, observed := logging.NewObservedTestLogger(t)
			tp, recorded := observability.NewRecordingTracerProvider(t)
			qt := newObservedQueryTracer(t, logger, otelpgx.WithTracerProvider(tp))
			qt.slowThreshold = 0

			startedCtx := qt.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
			qt.TraceQueryEnd(startedCtx, nil, pgx.TraceQueryEndData{})

			_, querySpanID := testkit.SpanIDsOf(startedCtx)
			require.NotEqual(t, parentSpanID, querySpanID)
			spans := recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, querySpanID, spans[0].SpanContext().SpanID().String())
			assert.Equal(t, parentSpanID, spans[0].Parent().SpanID().String())

			entries := observed.FilterMessage("DB query completed").All()
			require.Len(t, entries, 1)
			assert.Equal(t, parentSpanID, entries[0].ContextMap()[logging.ParentSpanIDKey])
		})

		t.Run("診断対象の接続から実際のPIDを取得してログに引き継ぐ", func(t *testing.T) {
			t.Parallel()
			dbCfg, osCfg, _ := newMeasurementConfigs(t)
			cfg, err := pgx.ParseConfig(DSNWithTimeZoneString(dbCfg, osCfg))
			require.NoError(t, err)
			logger, observed := logging.NewObservedTestLogger(t)
			cfg.Tracer = newObservedQueryTracer(t, logger)
			conn, err := pgx.ConnectConfig(t.Context(), cfg)
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close(t.Context())) }()
			var pid int
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&pid))
			conn.PgConn().CustomData()[explainConnectionKey] = true
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&pid))

			entries := observed.FilterMessage("DB query completed").All()
			require.Len(t, entries, 2)
			assert.NotContains(t, entries[0].ContextMap(), "db_backend_pid")
			assert.EqualValues(t, pid, entries[1].ContextMap()["db_backend_pid"])
		})
	})
}

func Test_queryTracer_endFields_Mask(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("maskArgs が true の場合は args 件数フィールドが付かない", func(t *testing.T) {
			t.Parallel()

			ld := queryLogData{
				sql:   "SELECT $1",
				args:  []any{"secret"},
				start: time.Now(),
			}

			maskedLogger, maskedLogs := logging.NewObservedTestLogger(t)
			qtMasked := newObservedQueryTracer(t, maskedLogger)
			qtMasked.maskArgs = true
			qtMasked.slowThreshold = time.Second
			qtMasked.TraceQueryEnd(
				context.WithValue(context.Background(), queryLogKey{}, ld), nil, pgx.TraceQueryEndData{},
			)

			plainLogger, plainLogs := logging.NewObservedTestLogger(t)
			qtPlain := newObservedQueryTracer(t, plainLogger)
			qtPlain.maskArgs = false
			qtPlain.slowThreshold = time.Second
			qtPlain.TraceQueryEnd(
				context.WithValue(context.Background(), queryLogKey{}, ld), nil, pgx.TraceQueryEndData{},
			)

			maskedEntries := maskedLogs.FilterMessage("DB query completed").All()
			require.Len(t, maskedEntries, 1)
			plainEntries := plainLogs.FilterMessage("DB query completed").All()
			require.Len(t, plainEntries, 1)

			// マスク時は args 件数キーが付かず、非マスク時は付く。
			assert.NotContains(t, maskedEntries[0].ContextMap(), logging.QueryArgsCountKey)
			assert.Contains(t, plainEntries[0].ContextMap(), logging.QueryArgsCountKey)
		})
	})
}

func Test_timeoutCause(t *testing.T) {
	t.Parallel()

	canceledBy := func(cause error) context.Context {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(cause)
		return ctx
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功はそのまま返す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, timeoutCause(canceledBy(errTxTimeout), nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れを理由に取り消したときの取り消しは、期限切れになる", func(t *testing.T) {
			t.Parallel()
			err := timeoutCause(canceledBy(errTxTimeout), context.Canceled)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, errorClassTimeout, classifyErrorClass(err))
		})

		t.Run("理由の無い取り消しは、取り消しのまま返す", func(t *testing.T) {
			t.Parallel()
			err := timeoutCause(canceledBy(nil), context.Canceled)
			require.ErrorIs(t, err, context.Canceled)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("期限切れで先に終わった tx のエラーは、期限切れになる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, timeoutCause(canceledBy(errTxTimeout), sql.ErrTxDone), context.DeadlineExceeded)
		})

		t.Run("印と同じ文の別のエラーが理由なら、取り消しのまま返す", func(t *testing.T) {
			t.Parallel()
			err := timeoutCause(canceledBy(xerrors.New(errTxTimeout.Error())), context.Canceled)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("tx の外で付いた期限切れの理由では、取り消しのまま返す", func(t *testing.T) {
			t.Parallel()
			err := timeoutCause(canceledBy(context.DeadlineExceeded), context.Canceled)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
		})

		t.Run("取り消し以外のエラーは、期限切れの後でもそのまま返す", func(t *testing.T) {
			t.Parallel()
			require.Equal(t, errQueryForTest, timeoutCause(canceledBy(errTxTimeout), errQueryForTest))
		})
	})
}

func Test_queryTracer_recordQueryMetric(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("recorderが設定されている場合はObserveが呼ばれる", func(t *testing.T) {
			t.Parallel()

			rec := &fakeQueryRecorder{}
			qt := &queryTracer{recorder: rec}
			qt.recordQueryMetric(context.Background(), "SELECT 1", time.Millisecond, nil)

			assert.Len(t, rec.observed, 1)
		})

		t.Run("recorderがnilの場合は何もしない", func(t *testing.T) {
			t.Parallel()

			qt := &queryTracer{recorder: nil}
			// nil recorder でも panic せず no-op で終了する。
			qt.recordQueryMetric(context.Background(), "SELECT 1", time.Millisecond, nil)
		})
	})
}

func Test_queryTracer_endFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		ld := queryLogData{sql: "SELECT $1", args: []any{"secret"}, start: time.Now()}

		t.Run("maskArgsがfalseの場合はargs件数フィールドを含むフィールド列を返す", func(t *testing.T) {
			t.Parallel()

			qt, _ := newTestQueryTracer(t)
			qt.maskArgs = false
			plain := qt.endFields(ld, time.Millisecond, nil)

			qt.maskArgs = true
			masked := qt.endFields(ld, time.Millisecond, nil)

			// マスク時は args を nil にするため args_count フィールドが 1 つ減る。
			assert.Len(t, masked, len(plain)-1)
		})

		t.Run("実行計画を記録する接続のPIDをログに含める", func(t *testing.T) {
			t.Parallel()
			qt, _ := newTestQueryTracer(t)

			withPID := ld
			withPID.backendPID = 123
			assert.Contains(t, qt.endFields(withPID, time.Millisecond, nil), logging.Int("db_backend_pid", 123))
		})
	})
}

func Test_withoutResultFormats(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の結果の形式の指定だけを除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []any{1, "a"}, withoutResultFormats([]any{pgx.QueryResultFormatsByOID{}, 1, "a"}))
		})

		t.Run("指定が無ければ、引数をそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []any{1, "a"}, withoutResultFormats([]any{1, "a"}))
		})

		t.Run("引数が無ければ、空のまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, withoutResultFormats(nil))
		})
	})
}

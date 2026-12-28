package testkit

import (
	"context"
	"slices"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/logging"

	"github.com/exaring/otelpgx"
	"github.com/stretchr/testify/require"
)

// ObservedQuery は、計測に記録された文の名前と結果です。名前の無い文の Name は "unknown" です。
type ObservedQuery struct {
	Name       string
	Status     string
	ErrorClass string
}

type queryObserver func(ObservedQuery)

// NewObservedTestDB は、BEGIN・COMMIT・ROLLBACK を除く文が終わるたびに observe を呼ぶ、専用の接続の DB を作ります。
// observe は文を実行した goroutine で、呼び出し元へ結果が返る前に呼ばれます。
// 文を並行して実行するときは、observe の側で同期してください。
// WithinTx は共有の接続を使うため、トランザクションは返した DB から driver.NewTransactionManager で始めてください。
func NewObservedTestDB(t *testing.T, observe func(ObservedQuery), edits ...func(*config.Loader)) driver.DatabaseDriver {
	t.Helper()

	cfg := config.MockConfigForTest(t, edits...)
	dbCfg := config.NewDatabaseConfig(cfg)
	tracer := driver.NewQueryTracer(
		dbCfg, config.NewObservabilityConfig(cfg), otelpgx.NewTracer(), queryObserver(observe),
		logging.NewTestLogger(t), logging.NewTestLogFieldBuilder(t),
	)
	db, err := driver.NewTracedDB(
		dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg), tracer,
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return db
}

func (o queryObserver) Observe(_ context.Context, attrs driver.QueryAttrs) {
	if slices.Contains([]string{"begin", "commit", "rollback"}, attrs.Operation) {
		return
	}
	o(ObservedQuery{Name: attrs.QueryName, Status: attrs.Status, ErrorClass: attrs.ErrorClass})
}

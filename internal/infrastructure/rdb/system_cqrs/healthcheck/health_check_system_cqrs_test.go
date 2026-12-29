package healthcheck

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/healthcheck/query"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &systemQuery{
		tracer: tf.Infra(),
		db:     testDB,
	}
	actual := New(testDB, tf)

	assert.Equal(t, expected, actual)
}

func Test_systemQuery_CheckDBHealth(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	s := &systemQuery{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DBのヘルスチェックが成功する", func(t *testing.T) {
			t.Parallel()

			res, err := s.CheckDBHealth(t.Context())
			require.NoError(t, err)
			assert.True(t, res.Ready)
			assert.Positive(t, res.Latency)
			assert.NotZero(t, res.RespondedAt)
		})

		t.Run("計測に文を残さない", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })

			_, err := (&systemQuery{tracer: lt, db: db}).CheckDBHealth(t.Context())
			require.NoError(t, err)
			assert.Empty(t, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			res, err := s.CheckDBHealth(ctx)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.False(t, res.Ready)
		})

		t.Run("接続が切れれば失敗し、次につなぎ直せなければErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			relayed, relay := newRelayedQuery(t)
			_, err := relayed.CheckDBHealth(t.Context())
			require.NoError(t, err)
			require.NoError(t, relay.Close())

			res, err := relayed.CheckDBHealth(t.Context())
			require.Error(t, err)
			assert.Equal(t, query.DBHealth{}, res)

			res, err = relayed.CheckDBHealth(t.Context())
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, query.DBHealth{}, res)
		})

		t.Run("返事が無ければ、期限でErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			relayed, relay := newRelayedQuery(t)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			relay.Expect(txpoc.CommandOther, &txpoc.Directive{Action: txpoc.ActionHoldRequest, Release: release})

			requireTimedOut(t, relayed)
		})

		t.Run("poolに空きが無ければ、期限でErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			busy, _ := newRelayedQuery(t)
			conn, err := busy.db.Conn(t.Context())
			require.NoError(t, err)
			defer func() { require.NoError(t, conn.Close()) }()

			requireTimedOut(t, busy)
		})
	})
}

// newRelayedQuery は、中継を通る接続を 1 本だけ持つ systemQuery と、その中継を返します。
func newRelayedQuery(t *testing.T) (*systemQuery, *txpoc.Relay) {
	t.Helper()

	direct := config.NewDatabaseConfig(config.MockConfigForTest(t))
	relay, err := txpoc.StartRelay(context.Background(), net.JoinHostPort(direct.Host(), strconv.Itoa(direct.Port())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })
	host, port, err := net.SplitHostPort(relay.Addr())
	require.NoError(t, err)
	relayPort, err := strconv.Atoi(port)
	require.NoError(t, err)
	db := testkit.NewObservedTestDB(t, func(testkit.ObservedQuery) {}, func(in *config.Loader) {
		in.Database.Host, in.Database.Port = host, relayPort
		in.DBConnection.MaxConns, in.DBConnection.MinConns = 1, 0
	})
	return &systemQuery{tracer: observability.NewMockInfraLayerTracer(t), db: db}, relay
}

func requireTimedOut(t *testing.T, s *systemQuery) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	res, err := s.CheckDBHealth(ctx)
	require.ErrorIs(t, err, apperror.ErrUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, query.DBHealth{}, res)
}

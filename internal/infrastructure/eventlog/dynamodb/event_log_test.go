package dynamodb

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/realtime"
)

// この table は expires_at（= OccurredAt + 保持期間）に TTL を張っている（TableSpec）。
// 固定日時を使うと保持期間の経過後に fixture が期限切れになり、DynamoDB Local の掃除が assert より
// 先に走るようになる。したがって OccurredAt は実行時刻を基準にする。
var occurredAt = time.Now().UTC().Truncate(time.Millisecond)

// newStore は、実行ごとに一意な table を DynamoDB Local に作り、それを指す store を返します。
func newStore(t *testing.T) *store {
	t.Helper()

	c := testkit.NewTestClient(t)
	table := testkit.TableName(t, "event_log")
	require.NoError(t, dynamodbclient.EnsureTable(t.Context(), c, TableSpec(table)))
	testkit.DeleteOnCleanup(t, c, table)

	return &store{c: c, table: table, tracer: observability.NewNoopTracerFactory(t).Infra()}
}

func event(stream realtime.StreamID, seq realtime.Sequence, id string) realtime.DeliveryEvent {
	return realtime.DeliveryEvent{
		EventID:       id,
		StreamID:      stream,
		Sequence:      seq,
		Type:          "inquiry.message.appended.v1",
		OccurredAt:    occurredAt,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"seq":` + seq.String() + `}`),
	}
}

func seed(t *testing.T, s *store, stream realtime.StreamID, n int) {
	t.Helper()

	for i := 1; i <= n; i++ {
		require.NoError(t, s.Append(t.Context(), event(stream, realtime.Sequence(i), "evt-"+strconv.Itoa(i))))
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	s := New(testkit.NewTestClient(t), "realtime_event_log_test", observability.NewNoopTracerFactory(t))
	assert.NotNil(t, s)
}

func Test_store_Append(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空いている位置へ書ける", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Append(t.Context(), event("s", 1, "evt-1")))

			got, ok, err := s.Find(t.Context(), "s", 1)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, event("s", 1, "evt-1"), got)
		})

		t.Run("同じ EventID の再 append は成功する（outbox retry に対して冪等）", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Append(t.Context(), event("s", 1, "evt-1")))
			require.NoError(t, s.Append(t.Context(), event("s", 1, "evt-1")))

			res, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s"})
			require.NoError(t, err)
			assert.Len(t, res.Events, 1)
		})

		t.Run("event だけが保存され位置が進んでいない状態からの再 append で、位置が進む", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			e := event("s", 1, "evt-1")
			_, err := s.c.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String(s.table), Item: toItem(e)})
			require.NoError(t, err)

			before, err := s.AppendedThrough(t.Context(), "s")
			require.NoError(t, err)
			require.Equal(t, realtime.Sequence(0), before)

			require.NoError(t, s.Append(t.Context(), e))

			after, err := s.AppendedThrough(t.Context(), "s")
			require.NoError(t, err)
			assert.Equal(t, realtime.Sequence(1), after)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ位置に別の EventID があれば ErrSequenceConflict を返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Append(t.Context(), event("s", 1, "evt-1")))

			err := s.Append(t.Context(), event("s", 1, "evt-other"))
			require.ErrorIs(t, err, realtime.ErrSequenceConflict)
		})

		t.Run("不正な封筒は書かずに拒否する", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			e := event("s", 1, "")
			require.ErrorIs(t, s.Append(t.Context(), e), realtime.ErrInvalidEvent)

			_, ok, err := s.Find(t.Context(), "s", 1)
			require.NoError(t, err)
			assert.False(t, ok)
		})

		t.Run("table が無ければ ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			require.ErrorIs(t, s.Append(t.Context(), event("s", 1, "evt-1")), apperror.ErrUnavailable)
		})
	})
}

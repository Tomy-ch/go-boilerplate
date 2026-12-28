package dynamodb

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	smithymiddleware "github.com/aws/smithy-go/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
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

// failingUpdate は、UpdateItem だけを送信せずに失敗させる store を返します。
func failingUpdate(s *store) *store {
	c := dynamodb.New(s.c.Options(), func(o *dynamodb.Options) {
		o.APIOptions = append(o.APIOptions, func(stack *smithymiddleware.Stack) error {
			return stack.Initialize.Add(smithymiddleware.InitializeMiddlewareFunc("failUpdate", func(
				ctx context.Context, in smithymiddleware.InitializeInput, next smithymiddleware.InitializeHandler,
			) (smithymiddleware.InitializeOutput, smithymiddleware.Metadata, error) {
				if _, ok := in.Parameters.(*dynamodb.UpdateItemInput); ok {
					return smithymiddleware.InitializeOutput{}, smithymiddleware.Metadata{}, xerrors.New("update refused")
				}

				return next.HandleInitialize(ctx, in)
			}), smithymiddleware.Before)
		})
	})

	return &store{c: c, table: s.table, tracer: s.tracer}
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

		t.Run("位置の更新だけが失敗すると、event は残したまま ErrUnavailable を返し、再 append で位置が進む", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			e := event("s", 1, "evt-1")
			require.ErrorIs(t, failingUpdate(s).Append(t.Context(), e), apperror.ErrUnavailable)

			_, ok, err := s.Find(t.Context(), "s", 1)
			require.NoError(t, err)
			require.True(t, ok)

			before, err := s.AppendedThrough(t.Context(), "s")
			require.NoError(t, err)
			require.Equal(t, realtime.Sequence(0), before)

			require.NoError(t, s.Append(t.Context(), e))

			after, err := s.AppendedThrough(t.Context(), "s")
			require.NoError(t, err)
			assert.Equal(t, realtime.Sequence(1), after)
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

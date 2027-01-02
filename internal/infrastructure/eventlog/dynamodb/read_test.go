package dynamodb

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/realtime"
)

// putRaw は、Append を通さずに item をそのまま保存します。
func putRaw(t *testing.T, s *store, item map[string]types.AttributeValue) {
	t.Helper()

	_, err := s.c.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String(s.table), Item: item})
	require.NoError(t, err)
}

// malformedItem は、stream "s" の位置 1 に置く、schema_version が数値でない item です。
func malformedItem() map[string]types.AttributeValue {
	item := toItem(event("s", 1, "evt-1"))
	item[attrSchemaVersion] = &types.AttributeValueMemberS{Value: "x"}

	return item
}

func Test_store_ReadAfter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cursor より後ろを昇順に返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "s", 5)

			res, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s", After: 2})
			require.NoError(t, err)
			require.Len(t, res.Events, 3)
			assert.Equal(t, realtime.Sequence(3), res.Events[0].Sequence)
			assert.Equal(t, realtime.Sequence(5), res.Events[2].Sequence)
			assert.False(t, res.HasMore)
		})

		t.Run("Limit で打ち切られると HasMore が true になり、最後の sequence から続きが読める", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "s", 5)

			first, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s", Limit: 2})
			require.NoError(t, err)
			require.Len(t, first.Events, 2)
			assert.True(t, first.HasMore)

			rest, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s", After: first.Events[1].Sequence, Limit: 10})
			require.NoError(t, err)
			require.Len(t, rest.Events, 3)
			assert.Equal(t, realtime.Sequence(3), rest.Events[0].Sequence)
			assert.False(t, rest.HasMore)
		})

		t.Run("件数が Limit に届く前に容量の上限で打ち切られても HasMore が true になり、続きが読める", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			payload := json.RawMessage(`"` + strings.Repeat("a", 60*1024) + `"`)
			for i := 1; i <= 20; i++ {
				e := event("s", realtime.Sequence(i), "evt-"+strconv.Itoa(i))
				e.Payload = payload
				require.NoError(t, s.Append(t.Context(), e))
			}

			first, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s", Limit: 100})
			require.NoError(t, err)
			require.NotEmpty(t, first.Events)
			require.Less(t, len(first.Events), 20)
			assert.True(t, first.HasMore)

			last := first.Events[len(first.Events)-1].Sequence
			rest, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s", After: last, Limit: 100})
			require.NoError(t, err)
			require.Len(t, rest.Events, 20-len(first.Events))
			assert.Equal(t, last+1, rest.Events[0].Sequence)
			assert.False(t, rest.HasMore)
		})

		t.Run("After が 0 なら先頭から読む", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "s", 2)

			res, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s"})
			require.NoError(t, err)
			require.Len(t, res.Events, 2)
			assert.Equal(t, realtime.Sequence(1), res.Events[0].Sequence)
		})

		t.Run("別 stream の event は混ざらない", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "a", 2)
			seed(t, s, "b", 3)

			res, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "a"})
			require.NoError(t, err)
			assert.Len(t, res.Events, 2)
		})

		t.Run("保持期間より古い event も OccurredAt を保ったまま返す（失効の判定は usecase）", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			old := event("s", 1, "evt-old")
			old.OccurredAt = time.Now().UTC().Add(-2 * realtime.EventLogRetention).Truncate(time.Millisecond)

			// toItem は expires_at を OccurredAt + 保持期間で決めるため、Append で書くと行が
			// 期限切れのまま保存され、TTL の掃除が assert より先に走り得る。ここで確かめたいのは
			// 「store が失効で絞り込まない」ことであって TTL の挙動ではないので、expires_at だけ
			// 未来へ置き換えて直接書き込む。
			item := toItem(old)
			item[attrExpiresAt] = &types.AttributeValueMemberN{
				Value: strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10),
			}
			putRaw(t, s, item)

			res, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s"})
			require.NoError(t, err)
			require.Len(t, res.Events, 1)
			assert.True(t, res.Events[0].OccurredAt.Equal(old.OccurredAt))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("table が無ければ ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			_, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s"})
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("item の形が崩れていれば ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			putRaw(t, s, malformedItem())

			_, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s"})
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("途中の item の event_id が欠けていれば、ErrInternal を返し、読めた分も返さない", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "s", 1)
			item := toItem(event("s", 2, "evt-2"))
			delete(item, attrEventID)
			putRaw(t, s, item)

			got, err := s.ReadAfter(t.Context(), realtime.ReadAfterQuery{StreamID: "s"})
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Empty(t, got)
		})
	})
}

func Test_store_Latest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後の event を返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "s", 3)

			got, ok, err := s.Latest(t.Context(), "s")
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, realtime.Sequence(3), got.Sequence)
		})

		t.Run("event が無ければ ok=false", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)

			_, ok, err := s.Latest(t.Context(), "empty")
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("table が無ければ ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			_, _, err := s.Latest(t.Context(), "s")
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("item の形が崩れていれば ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			putRaw(t, s, malformedItem())

			_, _, err := s.Latest(t.Context(), "s")
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_store_Find(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定位置の event を返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			seed(t, s, "s", 3)

			got, ok, err := s.Find(t.Context(), "s", 2)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, "evt-2", got.EventID)
		})

		t.Run("無い位置は ok=false", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)

			_, ok, err := s.Find(t.Context(), "s", 9)
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("table が無ければ ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			_, _, err := s.Find(t.Context(), "s", 1)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("item の形が崩れていれば ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			putRaw(t, s, malformedItem())

			_, _, err := s.Find(t.Context(), "s", 1)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

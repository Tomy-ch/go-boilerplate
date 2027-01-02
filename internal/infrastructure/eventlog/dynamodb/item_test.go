package dynamodb

import (
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/realtime"
)

func Test_key(t *testing.T) {
	t.Parallel()

	k := key("s", 42)
	assert.Equal(t, &types.AttributeValueMemberS{Value: "s"}, k[attrStreamID])
	assert.Equal(t, &types.AttributeValueMemberN{Value: "42"}, k[attrSequence])
}

func Test_toItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("封筒の属性を写し、expires_at は OccurredAt + 保持期間の epoch 秒になる", func(t *testing.T) {
			t.Parallel()

			e := event("s", 7, "evt-7")
			// 書式（RFC3339・ミリ秒・Z）を literal で固定したいので、ここだけ日時を据える。
			// toItem は純粋関数で DynamoDB に触れないため、TTL の影響を受けない。
			e.OccurredAt = time.Date(2026, time.August, 29, 1, 2, 3, 456000000, time.UTC)
			item := toItem(e)

			assert.Equal(t, &types.AttributeValueMemberS{Value: "evt-7"}, item[attrEventID])
			assert.Equal(t, &types.AttributeValueMemberS{Value: "2026-08-29T01:02:03.456Z"}, item[attrOccurredAt])
			assert.Equal(t, &types.AttributeValueMemberN{Value: "1"}, item[attrSchemaVersion])
			assert.Equal(t, &types.AttributeValueMemberB{Value: []byte(`{"seq":7}`)}, item[attrPayload])
			wantExpires := strconv.FormatInt(e.OccurredAt.Add(realtime.EventLogRetention).Unix(), 10)
			assert.Equal(t, &types.AttributeValueMemberN{Value: wantExpires}, item[attrExpiresAt])
		})

		t.Run("Origin は文字列の Map 属性になる", func(t *testing.T) {
			t.Parallel()

			e := event("s", 1, "evt-1")
			e.Origin = map[string]string{"traceparent": "00-t-s-01"}
			assert.Equal(t, &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{
				"traceparent": &types.AttributeValueMemberS{Value: "00-t-s-01"},
			}}, toItem(e)[attrOrigin])
		})

		t.Run("Origin が空なら属性を持たない", func(t *testing.T) {
			t.Parallel()

			assert.NotContains(t, toItem(event("s", 1, "evt-1")), attrOrigin)
		})

		t.Run("payload が空なら属性を持たない", func(t *testing.T) {
			t.Parallel()

			e := event("s", 1, "evt-1")
			e.Payload = nil
			_, has := toItem(e)[attrPayload]
			assert.False(t, has)
		})
	})
}

func Test_fromItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("toItem の結果を封筒に戻せる", func(t *testing.T) {
			t.Parallel()

			e := event("s", 7, "evt-7")
			e.Type = "purchase.created.v1"
			e.Origin = map[string]string{"traceparent": "00-t-s-01"}
			got, err := fromItem(toItem(e))
			require.NoError(t, err)
			assert.Equal(t, e, got)
		})

		t.Run("payload 属性が無ければ nil になる", func(t *testing.T) {
			t.Parallel()

			e := event("s", 1, "evt-1")
			e.Payload = nil
			got, err := fromItem(toItem(e))
			require.NoError(t, err)
			assert.Nil(t, got.Payload)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sequence が数値でなければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrSequence] = &types.AttributeValueMemberS{Value: "x"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("schema_version が数値でなければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			_, err := fromItem(malformedItem())
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("schema_version が負なら ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrSchemaVersion] = &types.AttributeValueMemberN{Value: "-1"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("schema_version が int の範囲外なら ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrSchemaVersion] = &types.AttributeValueMemberN{Value: "4294967296"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("occurred_at が時刻でなければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrOccurredAt] = &types.AttributeValueMemberS{Value: "yesterday"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), "occurred_at is not a timestamp")
			assert.NotContains(t, err.Error(), "yesterday")
		})

		t.Run("event_id が無ければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			delete(item, attrEventID)
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), attrEventID)
		})

		t.Run("event_id が空なら ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrEventID] = &types.AttributeValueMemberS{Value: ""}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), attrEventID)
		})

		t.Run("event_id が文字列でなければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrEventID] = &types.AttributeValueMemberN{Value: "1"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), attrEventID)
		})

		t.Run("event_type が無ければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			delete(item, attrType)
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), attrType)
		})

		t.Run("event_type が空なら ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrType] = &types.AttributeValueMemberS{Value: ""}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), attrType)
		})

		t.Run("event_type が文字列でなければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			item := toItem(event("s", 1, "evt-1"))
			item[attrType] = &types.AttributeValueMemberN{Value: "1"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Contains(t, err.Error(), attrType)
		})
	})
}

func Test_requiredStringAttr(t *testing.T) {
	t.Parallel()

	item := map[string]types.AttributeValue{
		"text":   &types.AttributeValueMemberS{Value: "v"},
		"empty":  &types.AttributeValueMemberS{Value: ""},
		"number": &types.AttributeValueMemberN{Value: "4096"},
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空でない文字列を返す", func(t *testing.T) {
			t.Parallel()

			got, err := requiredStringAttr(item, "text")
			require.NoError(t, err)
			assert.Equal(t, "v", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い属性は ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			_, err := requiredStringAttr(item, "missing")
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("空の属性は ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			_, err := requiredStringAttr(item, "empty")
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("文字列でない属性は、値を文に出さず ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			_, err := requiredStringAttr(item, "number")
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.NotContains(t, err.Error(), "4096")
		})
	})
}

func Test_originAttr(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Map 属性の文字列要素を carrier へ戻す", func(t *testing.T) {
			t.Parallel()

			got := originAttr(map[string]types.AttributeValue{
				attrOrigin: &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{
					"traceparent": &types.AttributeValueMemberS{Value: "00-t-s-01"},
				}},
			})

			assert.Equal(t, map[string]string{"traceparent": "00-t-s-01"}, got)
		})

		t.Run("文字列でない要素は落とす", func(t *testing.T) {
			t.Parallel()

			got := originAttr(map[string]types.AttributeValue{
				attrOrigin: &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{
					"traceparent": &types.AttributeValueMemberS{Value: "00-t-s-01"},
					"bogus":       &types.AttributeValueMemberN{Value: "1"},
				}},
			})

			assert.Equal(t, map[string]string{"traceparent": "00-t-s-01"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("属性が無い・型が違う・空なら nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, originAttr(map[string]types.AttributeValue{}))
			assert.Nil(t, originAttr(map[string]types.AttributeValue{
				attrOrigin: &types.AttributeValueMemberS{Value: "not a map"},
			}))
			assert.Nil(t, originAttr(map[string]types.AttributeValue{
				attrOrigin: &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{}},
			}))
		})
	})
}

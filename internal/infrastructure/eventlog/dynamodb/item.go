package dynamodb

import (
	"encoding/json"
	"math"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

// itemKind は、item の形が崩れていたときのエラー文に載せる種類です。
const itemKind = "event log"

func key(streamID realtime.StreamID, seq realtime.Sequence) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		attrStreamID: &types.AttributeValueMemberS{Value: string(streamID)},
		attrSequence: &types.AttributeValueMemberN{Value: seq.String()},
	}
}

// toItem は、封筒を item に写します。
func toItem(e realtime.DeliveryEvent) map[string]types.AttributeValue {
	item := key(e.StreamID, e.Sequence)
	item[attrEventID] = &types.AttributeValueMemberS{Value: e.EventID}
	item[attrType] = &types.AttributeValueMemberS{Value: e.Type}
	item[attrOccurredAt] = &types.AttributeValueMemberS{Value: e.OccurredAt.UTC().Format(time.RFC3339Nano)}
	item[attrSchemaVersion] = &types.AttributeValueMemberN{Value: strconv.Itoa(e.SchemaVersion)}
	item[attrExpiresAt] = &types.AttributeValueMemberN{Value: strconv.FormatInt(e.OccurredAt.Add(realtime.EventLogRetention).Unix(), 10)}
	if len(e.Payload) > 0 {
		item[attrPayload] = &types.AttributeValueMemberB{Value: e.Payload}
	}

	if len(e.Origin) > 0 {
		origin := make(map[string]types.AttributeValue, len(e.Origin))
		for k, v := range e.Origin {
			origin[k] = &types.AttributeValueMemberS{Value: v}
		}

		item[attrOrigin] = &types.AttributeValueMemberM{Value: origin}
	}

	return item
}

// fromItem は、item を封筒に戻します。
func fromItem(item map[string]types.AttributeValue) (realtime.DeliveryEvent, error) {
	seq, err := dynamodbclient.NumberAttr(item, attrSequence, itemKind)
	if err != nil {
		return realtime.DeliveryEvent{}, err
	}

	version, err := dynamodbclient.NumberAttr(item, attrSchemaVersion, itemKind)
	if err != nil {
		return realtime.DeliveryEvent{}, err
	}

	if version < 0 || version > math.MaxInt32 {
		return realtime.DeliveryEvent{}, xerrors.Wrap(apperror.ErrInternal, "event log item: schema_version is out of range")
	}

	occurredAt, err := time.Parse(time.RFC3339Nano, dynamodbclient.StringAttr(item, attrOccurredAt))
	if err != nil {
		return realtime.DeliveryEvent{}, xerrors.Wrap(apperror.ErrInternal, "event log item: occurred_at is not a timestamp")
	}

	eventID, err := requiredStringAttr(item, attrEventID)
	if err != nil {
		return realtime.DeliveryEvent{}, err
	}

	eventType, err := requiredStringAttr(item, attrType)
	if err != nil {
		return realtime.DeliveryEvent{}, err
	}

	var payload json.RawMessage
	if b, ok := item[attrPayload].(*types.AttributeValueMemberB); ok {
		payload = json.RawMessage(b.Value)
	}

	return realtime.DeliveryEvent{
		EventID:       eventID,
		StreamID:      realtime.StreamID(dynamodbclient.StringAttr(item, attrStreamID)),
		Sequence:      realtime.Sequence(seq),
		Type:          eventType,
		OccurredAt:    occurredAt,
		SchemaVersion: int(version),
		Payload:       payload,
		Origin:        originAttr(item),
	}, nil
}

func requiredStringAttr(item map[string]types.AttributeValue, name string) (string, error) {
	v := dynamodbclient.StringAttr(item, name)
	if v == "" {
		return "", xerrors.Wrap(apperror.ErrInternal, itemKind+" item: "+name+" is not a non-empty string")
	}

	return v, nil
}

// originAttr は、起点 trace の carrier を item から復元します。無ければ nil です。文字列でない要素は
// 落とします。link が欠けるだけなので、配送は止めません。
func originAttr(item map[string]types.AttributeValue) map[string]string {
	m, ok := item[attrOrigin].(*types.AttributeValueMemberM)
	if !ok || len(m.Value) == 0 {
		return nil
	}

	origin := make(map[string]string, len(m.Value))
	for k, v := range m.Value {
		if s, ok := v.(*types.AttributeValueMemberS); ok {
			origin[k] = s.Value
		}
	}

	return origin
}

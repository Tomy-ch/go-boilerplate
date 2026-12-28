package dynamodb

import (
	"context"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/usecase/boundary/realtime"
)

const (
	// defaultReadLimit は、ReadAfter の Limit が 0 以下のときの 1 回の件数です。
	defaultReadLimit = 100
	// maxReadLimit は、1 回の Query に渡す件数の上限です。DynamoDB は 1 MiB で打ち切るので、
	// これを超えても HasMore で続きを読むだけで意味が変わりません。
	maxReadLimit = 1000
)

// ReadAfter は、cursor より後ろを昇順に強い一貫性で読みます。件数は Limit で切りますが、
// DynamoDB は 1 MiB でも打ち切るため、続きの有無は LastEvaluatedKey で判断します。
func (s *store) ReadAfter(ctx context.Context, q realtime.ReadAfterQuery) (realtime.ReadAfterResult, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	limit := q.Limit
	if limit <= 0 {
		limit = defaultReadLimit
	}

	if limit > maxReadLimit {
		limit = maxReadLimit
	}

	out, err := s.c.Query(ctx, &dynamodb.QueryInput{
		TableName:                aws.String(s.table),
		KeyConditionExpression:   aws.String(attrStreamID + " = :s AND #seq > :after"),
		ExpressionAttributeNames: map[string]string{"#seq": attrSequence},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":s":     &types.AttributeValueMemberS{Value: string(q.StreamID)},
			":after": &types.AttributeValueMemberN{Value: q.After.String()},
		},
		ConsistentRead:   aws.Bool(true),
		ScanIndexForward: aws.Bool(true),
		Limit:            aws.Int32(limit),
	})
	if err != nil {
		return realtime.ReadAfterResult{}, dynamodbclient.Normalize(err, "read after")
	}

	events := make([]realtime.DeliveryEvent, 0, len(out.Items))
	for _, item := range out.Items {
		e, err := fromItem(item)
		if err != nil {
			return realtime.ReadAfterResult{}, err
		}

		events = append(events, e)
	}

	return realtime.ReadAfterResult{Events: events, HasMore: len(out.LastEvaluatedKey) > 0}, nil
}

// Latest は、stream の最後の event を降順 1 件の読み取りで返します。
// watermark item は event ではないので、位置で除きます。
func (s *store) Latest(ctx context.Context, streamID realtime.StreamID) (realtime.DeliveryEvent, bool, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	out, err := s.c.Query(ctx, &dynamodb.QueryInput{
		TableName:                aws.String(s.table),
		KeyConditionExpression:   aws.String(attrStreamID + " = :s AND #seq > :watermark"),
		ExpressionAttributeNames: map[string]string{"#seq": attrSequence},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":s":         &types.AttributeValueMemberS{Value: string(streamID)},
			":watermark": &types.AttributeValueMemberN{Value: strconv.Itoa(watermarkSequence)},
		},
		ConsistentRead:   aws.Bool(true),
		ScanIndexForward: aws.Bool(false),
		Limit:            aws.Int32(1),
	})
	if err != nil {
		return realtime.DeliveryEvent{}, false, dynamodbclient.Normalize(err, "latest")
	}

	if len(out.Items) == 0 {
		return realtime.DeliveryEvent{}, false, nil
	}

	e, err := fromItem(out.Items[0])
	if err != nil {
		return realtime.DeliveryEvent{}, false, err
	}

	return e, true, nil
}

// Find は、指定位置の event を強い一貫性で読みます。
func (s *store) Find(ctx context.Context, streamID realtime.StreamID, seq realtime.Sequence) (realtime.DeliveryEvent, bool, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	out, err := s.c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		Key:            key(streamID, seq),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return realtime.DeliveryEvent{}, false, dynamodbclient.Normalize(err, "find")
	}

	if len(out.Item) == 0 {
		return realtime.DeliveryEvent{}, false, nil
	}

	e, err := fromItem(out.Item)
	if err != nil {
		return realtime.DeliveryEvent{}, false, err
	}

	return e, true, nil
}

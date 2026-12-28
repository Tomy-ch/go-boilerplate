package dynamodb

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/usecase/boundary/realtime"
)

// AppendedThrough は、watermark item を強い一貫性で 1 件引きます。item が無い（1 度も追記して
// いない）ときは 0 を返します。この item は TTL を持たないので、event が消えても残ります。
func (s *store) AppendedThrough(ctx context.Context, streamID realtime.StreamID) (realtime.Sequence, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	out, err := s.c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		Key:            key(streamID, watermarkSequence),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return 0, dynamodbclient.Normalize(err, "read the append watermark")
	}

	if len(out.Item) == 0 {
		return 0, nil
	}

	seq, err := dynamodbclient.NumberAttr(out.Item, attrAppendedThrough, itemKind)
	if err != nil {
		return 0, err
	}

	return realtime.Sequence(seq), nil
}

// advanceWatermark は、追記済みの位置を seq まで進めます。後戻りさせないため、既存が seq 以上なら
// 書き換えません。event を書いた後に呼ぶので、ここで失敗しても watermark が event を追い越しません
// （呼出側の retry と Append の冪等性で埋まります）。
func (s *store) advanceWatermark(ctx context.Context, streamID realtime.StreamID, seq realtime.Sequence) error {
	_, err := s.c.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(s.table),
		Key:                 key(streamID, watermarkSequence),
		UpdateExpression:    aws.String("SET #w = :seq"),
		ConditionExpression: aws.String("attribute_not_exists(#w) OR #w < :seq"),
		ExpressionAttributeNames: map[string]string{
			"#w": attrAppendedThrough,
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":seq": &types.AttributeValueMemberN{Value: seq.String()},
		},
	})
	if err != nil && !dynamodbclient.IsConditionalCheckFailed(err) {
		return dynamodbclient.Normalize(err, "advance the append watermark")
	}

	return nil
}

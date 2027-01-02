package dynamodb

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

// store は、realtime.EventLogStore の DynamoDB 実装です。
type store struct {
	c      *dynamodb.Client
	table  string
	tracer observability.LayerTracer
}

// New は、table を指す EventLogStore 実装を生成します。
func New(c *dynamodb.Client, table string, tf observability.TracerFactory) realtime.EventLogStore {
	return &store{c: c, table: table, tracer: tf.Infra()}
}

// Append は、event を (StreamID, Sequence) の位置へ条件付きで書きます。位置が埋まっていたら
// 既存 item の EventID を読み比べ、同じなら成功（冪等）、違えば ErrSequenceConflict を返します。
// 追記済みの位置は、必ず event を書いた後に進めます。位置の更新に失敗するとエラーを返しますが、
// 位置が event を追い越すことはなく、呼出側の retry で埋まります。
func (s *store) Append(ctx context.Context, event realtime.DeliveryEvent) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	if err := event.Validate(); err != nil {
		return err
	}

	_, err := s.c.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           aws.String(s.table),
		Item:                toItem(event),
		ConditionExpression: aws.String("attribute_not_exists(" + attrStreamID + ")"),
	})
	if err == nil {
		return s.advanceWatermark(ctx, event.StreamID, event.Sequence)
	}

	if !dynamodbclient.IsConditionalCheckFailed(err) {
		return dynamodbclient.Normalize(err, "append event")
	}

	existing, ok, err := s.Find(ctx, event.StreamID, event.Sequence)
	if err != nil {
		return err
	}

	if !ok {
		return xerrors.Wrap(apperror.ErrUnavailable, "append event: position was taken but the item could not be read back")
	}

	if existing.EventID != event.EventID {
		return xerrors.Wrap(realtime.ErrSequenceConflict, "stream "+string(event.StreamID)+" sequence "+event.Sequence.String())
	}

	return s.advanceWatermark(ctx, event.StreamID, event.Sequence)
}

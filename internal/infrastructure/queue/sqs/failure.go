package sqs

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/worker"
)

const (
	// attrDataTypeString は、SQS メッセージ属性の DataType に指定する文字列型の値です。
	attrDataTypeString = "String"

	attrFailureReason      = "failure_reason"
	attrTraceparent        = "traceparent"
	failureReasonPermanent = "permanent"
)

// forwardedAttributes は、DLQ へ元の値のまま引き継ぐ受信属性です。
var forwardedAttributes = []string{AttrMessageID, AttrEventType, attrTraceparent}

var _ worker.FailureHandler = (*deadLetter)(nil)

// deadLetter は、worker.FailureHandler の SQS 実装です（Permanent を別キュー=DLQ へ送ります）。
// SQS の redrive policy に委ねる運用ではこの実装を配線せず、app は ReceiveCount 監視のみとします。
type deadLetter struct {
	api    API
	dlqURL string
	tracer observability.LayerTracer
}

// NewDeadLetter は、DLQ への退避を行う FailureHandler を生成します。
func NewDeadLetter(api API, dlqURL string, tf observability.TracerFactory) worker.FailureHandler {
	return &deadLetter{api: api, dlqURL: dlqURL, tracer: tf.Infra()}
}

// Fail は、永久失敗メッセージを DLQ へ SendMessage します。
// 引き継ぐ属性と、元のキューへ戻すときの注意は README.md の Dead-letter / redrive を参照してください。
// 失敗理由は分類カテゴリのみ属性に付与し、cause の詳細は載せません
// （cause が PII/内部詳細を含みうるため。詳細は engine 側のログに残ります）。
func (d *deadLetter) Fail(ctx context.Context, m worker.Message, _ error) error {
	ctx, endSpan := d.tracer.Start(ctx)
	defer endSpan()

	_, err := d.api.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:          aws.String(d.dlqURL),
		MessageBody:       aws.String(string(m.Body)),
		MessageAttributes: deadLetterAttributes(m),
	})
	return normalizeError(err)
}

func deadLetterAttributes(m worker.Message) map[string]types.MessageAttributeValue {
	attrs := make(map[string]types.MessageAttributeValue, len(forwardedAttributes)+1)
	for _, k := range forwardedAttributes {
		v := m.Attributes[k]
		if v == "" {
			continue
		}
		attrs[k] = types.MessageAttributeValue{
			DataType:    aws.String(attrDataTypeString),
			StringValue: aws.String(v),
		}
	}
	attrs[attrFailureReason] = types.MessageAttributeValue{
		DataType:    aws.String(attrDataTypeString),
		StringValue: aws.String(failureReasonPermanent),
	}
	return attrs
}

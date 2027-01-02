package sqs

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_sqs "go-boilerplate/internal/infrastructure/queue/sqs/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/pkg/xerrors"
)

func newConsumer(t *testing.T, api API) worker.Consumer {
	t.Helper()
	return NewConsumer(api, Config{QueueURL: "q", MaxMessages: 10}, observability.NewNoopTracerFactory(t))
}

func newConsumerWithConfig(t *testing.T, api API, cfg Config) worker.Consumer {
	t.Helper()
	return NewConsumer(api, cfg, observability.NewNoopTracerFactory(t))
}

func stringAttribute(v string) types.MessageAttributeValue {
	return types.MessageAttributeValue{DataType: aws.String("String"), StringValue: aws.String(v)}
}

func TestNewConsumer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API_Config_TracerFactory から Consumer を生成する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)

			c := NewConsumer(api, Config{QueueURL: "q"}, observability.NewNoopTracerFactory(t))

			assert.NotNil(t, c)
		})
	})
}

func TestNewDeadLetter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API_DLQURL_TracerFactory から FailureHandler を生成する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)

			dl := NewDeadLetter(api, "dlq", observability.NewNoopTracerFactory(t))

			assert.NotNil(t, dl)
		})
	})
}

func Test_consumer_Receive(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQS メッセージを broker 非依存の Message へ正規化する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
				Messages: []types.Message{{
					MessageId:     aws.String("id1"),
					Body:          aws.String("hello"),
					ReceiptHandle: aws.String("rh1"),
					Attributes: map[string]string{
						string(types.MessageSystemAttributeNameApproximateReceiveCount): "3",
						string(types.MessageSystemAttributeNameMessageGroupId):          "grp",
					},
					MessageAttributes: map[string]types.MessageAttributeValue{
						"traceparent": {DataType: aws.String(attrDataTypeString), StringValue: aws.String("tp-val")},
					},
				}},
			}, nil)

			msgs, err := newConsumer(t, api).Receive(context.Background(), 5)

			require.NoError(t, err)
			require.Len(t, msgs, 1)
			got := msgs[0]
			assert.Equal(t, "id1", got.ID)
			assert.Equal(t, "hello", string(got.Body))
			assert.Equal(t, 3, got.ReceiveCount)
			assert.Equal(t, "grp", got.PartitionKey)
			assert.Equal(t, "tp-val", got.Attributes["traceparent"])
			assert.Equal(t, "rh1", got.Attributes[worker.AttrReceiptHandle])
		})

		t.Run("StringValue が nil の属性と ReceiptHandle が nil のメッセージは予約キーを付与しない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
				Messages: []types.Message{{
					MessageId: aws.String("id1"),
					Body:      aws.String("hello"),
					MessageAttributes: map[string]types.MessageAttributeValue{
						"traceparent": {DataType: aws.String(attrDataTypeString), StringValue: nil},
					},
				}},
			}, nil)

			msgs, err := newConsumer(t, api).Receive(context.Background(), 5)

			require.NoError(t, err)
			require.Len(t, msgs, 1)
			assert.NotContains(t, msgs[0].Attributes, "traceparent")
			assert.NotContains(t, msgs[0].Attributes, worker.AttrReceiptHandle)
		})

		t.Run("ApproximateReceiveCount 属性が無い場合 ReceiveCount は 0 になる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
				Messages: []types.Message{{
					MessageId:     aws.String("id1"),
					Body:          aws.String("hello"),
					ReceiptHandle: aws.String("rh1"),
					Attributes: map[string]string{
						string(types.MessageSystemAttributeNameMessageGroupId): "grp",
					},
				}},
			}, nil)

			msgs, err := newConsumer(t, api).Receive(context.Background(), 5)

			require.NoError(t, err)
			require.Len(t, msgs, 1)
			assert.Equal(t, 0, msgs[0].ReceiveCount)
		})

		t.Run("メッセージが0件の場合は空スライスを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{Messages: nil}, nil)

			msgs, err := newConsumer(t, api).Receive(context.Background(), 5)

			require.NoError(t, err)
			assert.Empty(t, msgs)
		})

		t.Run("MaxMessages 設定が要求件数より小さい場合は設定値に丸める", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
					assert.Equal(t, int32(3), in.MaxNumberOfMessages)
					return &awssqs.ReceiveMessageOutput{}, nil
				},
			)

			cfg := Config{QueueURL: "q", MaxMessages: 3}
			msgs, err := newConsumerWithConfig(t, api, cfg).Receive(context.Background(), 5)

			require.NoError(t, err)
			assert.Empty(t, msgs)
		})

		t.Run("要求件数が SQS 上限を超える場合は10に丸める", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
					assert.Equal(t, int32(10), in.MaxNumberOfMessages)
					return &awssqs.ReceiveMessageOutput{}, nil
				},
			)

			cfg := Config{QueueURL: "q"}
			msgs, err := newConsumerWithConfig(t, api, cfg).Receive(context.Background(), 50)

			require.NoError(t, err)
			assert.Empty(t, msgs)
		})

		t.Run("要求件数が1未満の場合は1に補正する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
					assert.Equal(t, int32(1), in.MaxNumberOfMessages)
					return &awssqs.ReceiveMessageOutput{}, nil
				},
			)

			cfg := Config{QueueURL: "q"}
			msgs, err := newConsumerWithConfig(t, api, cfg).Receive(context.Background(), 0)

			require.NoError(t, err)
			assert.Empty(t, msgs)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

			msgs, err := newConsumer(t, api).Receive(context.Background(), 5)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Nil(t, msgs)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

			msgs, err := newConsumer(t, api).Receive(context.Background(), 5)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, msgs)
		})
	})
}

func Test_consumer_Ack(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("予約キーの receipt handle で DeleteMessage する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.DeleteMessageInput, _ ...func(*awssqs.Options)) (*awssqs.DeleteMessageOutput, error) {
					assert.Equal(t, "q", aws.ToString(in.QueueUrl))
					assert.Equal(t, "rh1", aws.ToString(in.ReceiptHandle))
					return &awssqs.DeleteMessageOutput{}, nil
				},
			)

			err := newConsumer(t, api).Ack(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			})

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

			err := newConsumer(t, api).Ack(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

			err := newConsumer(t, api).Ack(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			})

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_consumer_Nack(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("可視性を 0 にして即時再配送する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(0), in.VisibilityTimeout)
					assert.Equal(t, "rh1", aws.ToString(in.ReceiptHandle))
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).Nack(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			})

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

			err := newConsumer(t, api).Nack(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

			err := newConsumer(t, api).Nack(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			})

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_consumer_NackWithBackoff(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("可視性を遅延秒数に設定して遅延再配送する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(5), in.VisibilityTimeout)
					assert.Equal(t, "rh1", aws.ToString(in.ReceiptHandle))
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).NackWithBackoff(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 5*time.Second)

			require.NoError(t, err)
		})

		t.Run("遅延が0以下の場合は即時再配送する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(0), in.VisibilityTimeout)
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).NackWithBackoff(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 0)

			require.NoError(t, err)
		})

		t.Run("サブ秒の遅延は切り上げて可視性を1秒にする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(1), in.VisibilityTimeout)
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).NackWithBackoff(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 500*time.Millisecond)

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

			err := newConsumer(t, api).NackWithBackoff(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 5*time.Second)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

			err := newConsumer(t, api).NackWithBackoff(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 5*time.Second)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_consumer_Extend(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定時間で可視性を延長する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(30), in.VisibilityTimeout)
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).Extend(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 30*time.Second)

			require.NoError(t, err)
		})

		t.Run("端数のある延長は秒へ切り上げる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(2), in.VisibilityTimeout)
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).Extend(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 1500*time.Millisecond)

			require.NoError(t, err)
		})

		t.Run("延長が負でも可視性を1秒にする", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, int32(1), in.VisibilityTimeout)
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)

			err := newConsumer(t, api).Extend(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, -time.Second)

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

			err := newConsumer(t, api).Extend(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 30*time.Second)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

			err := newConsumer(t, api).Extend(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 30*time.Second)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_consumer_changeVisibility(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定のキューのメッセージへ、渡した秒数をそのまま送る", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.ChangeMessageVisibilityInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
					assert.Equal(t, "q", aws.ToString(in.QueueUrl))
					assert.Equal(t, "rh1", aws.ToString(in.ReceiptHandle))
					assert.Equal(t, int32(7), in.VisibilityTimeout)
					return &awssqs.ChangeMessageVisibilityOutput{}, nil
				},
			)
			c := &consumer{api: api, cfg: Config{QueueURL: "q"}}

			err := c.changeVisibility(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 7)

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)
			c := &consumer{api: api, cfg: Config{QueueURL: "q"}}

			err := c.changeVisibility(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 7)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().ChangeMessageVisibility(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)
			c := &consumer{api: api, cfg: Config{QueueURL: "q"}}

			err := c.changeVisibility(context.Background(), worker.Message{
				Attributes: map[string]string{worker.AttrReceiptHandle: "rh1"},
			}, 7)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_deadLetter_Fail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DLQ へ本文と失敗理由 permanent を SendMessage する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().SendMessage(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in *awssqs.SendMessageInput, _ ...func(*awssqs.Options)) (*awssqs.SendMessageOutput, error) {
					assert.Equal(t, "dlq", aws.ToString(in.QueueUrl))
					assert.Equal(t, "body", aws.ToString(in.MessageBody))
					assert.Equal(t, "permanent", aws.ToString(in.MessageAttributes["failure_reason"].StringValue))
					return &awssqs.SendMessageOutput{}, nil
				},
			)

			dl := NewDeadLetter(api, "dlq", observability.NewNoopTracerFactory(t))
			err := dl.Fail(context.Background(), worker.Message{Body: []byte("body")}, assert.AnError)

			require.NoError(t, err)
		})

		t.Run("退避したメッセージを再受信しても本文とイベント種別と message_id と traceparent が残る", func(t *testing.T) {
			t.Parallel()

			api := mock_sqs.NewMockAPI(gomock.NewController(t))
			sent := captureSendMessage(t, api)
			received := toMessage(types.Message{
				MessageId:     aws.String("broker-1"),
				ReceiptHandle: aws.String("rh1"),
				Body:          aws.String("body"),
				MessageAttributes: map[string]types.MessageAttributeValue{
					AttrMessageID:   {StringValue: aws.String("outbox-1")},
					AttrEventType:   {StringValue: aws.String("resource.deleted.v1")},
					attrTraceparent: {StringValue: aws.String("00-trace-span-01")},
				},
			})

			err := NewDeadLetter(api, "dlq", observability.NewNoopTracerFactory(t)).
				Fail(context.Background(), received, assert.AnError)
			require.NoError(t, err)
			require.NotNil(t, *sent)
			assert.Equal(t, map[string]types.MessageAttributeValue{
				AttrMessageID:     stringAttribute("outbox-1"),
				AttrEventType:     stringAttribute("resource.deleted.v1"),
				attrTraceparent:   stringAttribute("00-trace-span-01"),
				attrFailureReason: stringAttribute("permanent"),
			}, (*sent).MessageAttributes)

			again := toMessage(types.Message{
				MessageId:         aws.String("broker-2"),
				ReceiptHandle:     aws.String("rh2"),
				Body:              (*sent).MessageBody,
				MessageAttributes: (*sent).MessageAttributes,
			})
			assert.Equal(t, []byte("body"), again.Body)
			assert.Equal(t, map[string]string{
				AttrMessageID:            "outbox-1",
				AttrEventType:            "resource.deleted.v1",
				attrTraceparent:          "00-trace-span-01",
				attrFailureReason:        "permanent",
				worker.AttrReceiptHandle: "rh2",
			}, again.Attributes)
		})

		t.Run("失敗の原因の詳細を本文にも属性にも載せない", func(t *testing.T) {
			t.Parallel()

			api := mock_sqs.NewMockAPI(gomock.NewController(t))
			sent := captureSendMessage(t, api)

			err := NewDeadLetter(api, "dlq", observability.NewNoopTracerFactory(t)).
				Fail(context.Background(), worker.Message{Body: []byte("body")}, xerrors.New("secret detail"))

			require.NoError(t, err)
			require.NotNil(t, *sent)
			assert.Equal(t, "body", aws.ToString((*sent).MessageBody))
			assert.Equal(t, map[string]types.MessageAttributeValue{
				attrFailureReason: stringAttribute("permanent"),
			}, (*sent).MessageAttributes)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("API エラーは ErrUnavailable に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().SendMessage(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

			dl := NewDeadLetter(api, "dlq", observability.NewNoopTracerFactory(t))
			err := dl.Fail(context.Background(), worker.Message{Body: []byte("body")}, assert.AnError)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("context.Canceled は ErrCanceled に正規化される", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			api := mock_sqs.NewMockAPI(ctrl)
			api.EXPECT().SendMessage(gomock.Any(), gomock.Any()).Return(nil, context.Canceled)

			dl := NewDeadLetter(api, "dlq", observability.NewNoopTracerFactory(t))
			err := dl.Fail(context.Background(), worker.Message{Body: []byte("body")}, assert.AnError)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_deadLetterAttributes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引き継ぐ属性を String 型で元の値のまま載せる", func(t *testing.T) {
			t.Parallel()

			got := deadLetterAttributes(worker.Message{ID: "broker-1", Attributes: map[string]string{
				AttrMessageID:   "outbox-1",
				AttrEventType:   "resource.deleted.v1",
				attrTraceparent: "00-trace-span-01",
			}})

			assert.Equal(t, map[string]types.MessageAttributeValue{
				AttrMessageID:     stringAttribute("outbox-1"),
				AttrEventType:     stringAttribute("resource.deleted.v1"),
				attrTraceparent:   stringAttribute("00-trace-span-01"),
				attrFailureReason: stringAttribute("permanent"),
			}, got)
		})

		t.Run("ReceiptHandle と引き継ぎ対象外の属性は載せない", func(t *testing.T) {
			t.Parallel()

			got := deadLetterAttributes(worker.Message{Attributes: map[string]string{
				worker.AttrReceiptHandle: "rh1",
				"x-unknown":              "v",
			}})

			assert.Equal(t, map[string]types.MessageAttributeValue{
				attrFailureReason: stringAttribute("permanent"),
			}, got)
		})

		t.Run("欠けた属性と空の属性は broker の ID などで補わず省く", func(t *testing.T) {
			t.Parallel()

			got := deadLetterAttributes(worker.Message{ID: "broker-1", Attributes: map[string]string{AttrEventType: ""}})

			assert.Equal(t, map[string]types.MessageAttributeValue{
				attrFailureReason: stringAttribute("permanent"),
			}, got)
		})

		t.Run("受信属性に同名の失敗理由があっても permanent で上書きする", func(t *testing.T) {
			t.Parallel()

			got := deadLetterAttributes(worker.Message{Attributes: map[string]string{attrFailureReason: "spoofed"}})

			assert.Equal(t, stringAttribute("permanent"), got[attrFailureReason])
		})
	})
}

func Test_toMessage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("属性_ReceiptHandle_ReceiveCount_MessageGroupIdを反映する", func(t *testing.T) {
			t.Parallel()

			got := toMessage(types.Message{
				MessageId:     aws.String("id1"),
				Body:          aws.String("hello"),
				ReceiptHandle: aws.String("rh1"),
				Attributes: map[string]string{
					string(types.MessageSystemAttributeNameApproximateReceiveCount): "3",
					string(types.MessageSystemAttributeNameMessageGroupId):          "grp",
				},
				MessageAttributes: map[string]types.MessageAttributeValue{
					"traceparent": {DataType: aws.String(attrDataTypeString), StringValue: aws.String("tp-val")},
				},
			})

			assert.Equal(t, "id1", got.ID)
			assert.Equal(t, []byte("hello"), got.Body)
			assert.Equal(t, 3, got.ReceiveCount)
			assert.Equal(t, "grp", got.PartitionKey)
			assert.Equal(t, "tp-val", got.Attributes["traceparent"])
			assert.Equal(t, "rh1", got.Attributes[worker.AttrReceiptHandle])
		})

		t.Run("StringValueがnilの属性とReceiptHandleがnilは予約キーを付与しない", func(t *testing.T) {
			t.Parallel()

			got := toMessage(types.Message{
				MessageId: aws.String("id1"),
				Body:      aws.String("hello"),
				MessageAttributes: map[string]types.MessageAttributeValue{
					"traceparent": {DataType: aws.String(attrDataTypeString), StringValue: nil},
				},
			})

			assert.NotContains(t, got.Attributes, "traceparent")
			assert.NotContains(t, got.Attributes, worker.AttrReceiptHandle)
		})

		t.Run("ApproximateReceiveCountが無い場合ReceiveCountは0になる", func(t *testing.T) {
			t.Parallel()

			got := toMessage(types.Message{
				MessageId: aws.String("id1"),
				Body:      aws.String("hello"),
			})

			assert.Equal(t, 0, got.ReceiveCount)
		})
	})
}

func Test_visibilitySeconds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("秒未満の端数は切り上げる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, int32(3), visibilitySeconds(2*time.Second+1*time.Nanosecond))
		})

		t.Run("端数のない値はそのままの秒数を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, int32(30), visibilitySeconds(30*time.Second))
		})

		t.Run("サブ秒は即時再配送を避けるため下限1秒へ丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, int32(1), visibilitySeconds(time.Millisecond))
		})

		t.Run("0以下の値も下限1秒へ丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, int32(1), visibilitySeconds(0))
			assert.Equal(t, int32(1), visibilitySeconds(-5*time.Second))
		})
	})
}

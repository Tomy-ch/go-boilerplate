package aws

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_aws "go-boilerplate/internal/infrastructure/realtime/aws/mock"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

const (
	testTopicARN = "arn:aws:sns:us-east-1:000000000000:topic"
	testQueueURL = "http://localhost:4100/000000000000/realtime-test-inst-1"
	testQueueARN = "arn:aws:sqs:us-east-1:000000000000:realtime-test-inst-1"
	testSubARN   = testTopicARN + ":sub-1"
	// testOldSubARN は、作り直す前の購読です。
	testOldSubARN = testTopicARN + ":sub-0"
)

var (
	errSubstrate = xerrors.New("substrate failed")
	errRollback  = xerrors.New("rollback failed")
)

type subscriptionMocks struct {
	sns *mock_aws.MockSNSAPI
	sqs *mock_aws.MockSQSAPI
}

func newSubscription(t *testing.T) (*subscription, subscriptionMocks) {
	t.Helper()

	ctrl := gomock.NewController(t)
	m := subscriptionMocks{sns: mock_aws.NewMockSNSAPI(ctrl), sqs: mock_aws.NewMockSQSAPI(ctrl)}
	s, ok := NewInstanceSubscription(
		m.sns, m.sqs, SubscriptionTarget{TopicARN: testTopicARN, QueuePrefix: "realtime-test"},
		NewQueueAttributes(QueueAttributesInput{TopicARN: testTopicARN}), observability.NewNoopTracerFactory(t),
	).(*subscription)
	require.True(t, ok)

	return s, m
}

// attributesBuilderMock は、Build の結果を固定した AttributesBuilder の mock です。
func attributesBuilderMock(t *testing.T, attrs map[string]string, err error) AttributesBuilder {
	t.Helper()

	m := mock_aws.NewMockAttributesBuilder(gomock.NewController(t))
	m.EXPECT().Build(gomock.Any()).Return(attrs, err).AnyTimes()

	return m
}

// expectRawDeliveryFailure は、購読までは成功し、RawMessageDelivery の設定だけが失敗する呼び出し列を期待し、queue の作成を返します。
func expectRawDeliveryFailure(m subscriptionMocks) *gomock.Call {
	create := m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
	m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
		Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
	m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.SetQueueAttributesOutput{}, nil)
	m.sns.EXPECT().Subscribe(gomock.Any(), gomock.Any()).Return(&sns.SubscribeOutput{SubscriptionArn: awssdk.String(testSubARN)}, nil)
	m.sns.EXPECT().SetSubscriptionAttributes(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

	return create
}

// failRecreation は、一度準備できた受信先が消え、作り直しも途中で失敗した状態を作ります。
// unsubscribeErr と deleteErr は、その巻き戻しの結果です。
func failRecreation(t *testing.T, unsubscribeErr, deleteErr error) (*subscription, subscriptionMocks) {
	t.Helper()

	s, m := newSubscription(t)
	expectProvision(m)
	require.NoError(t, s.Provision(t.Context(), "inst-1"))
	s.subscriptionARN = testOldSubARN
	require.ErrorIs(t, s.classifyReceivingEnd(&sqstypes.QueueDoesNotExist{}, "receive notifications"), rt.ErrReceivingEndGone)

	expectRawDeliveryFailure(m).After(
		m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{SubscriptionArn: awssdk.String(testOldSubARN)}).
			Return(&sns.UnsubscribeOutput{}, nil),
	)
	expectUnsubscribe(m, unsubscribeErr)
	m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, deleteErr)
	require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

	return s, m
}

// requireNotReady は、Receive と Delete が受信先を使えないと報告することを確かめます。
func requireNotReady(t *testing.T, s *subscription) {
	t.Helper()

	_, err := s.Receive(t.Context(), 1)
	require.ErrorIs(t, err, rt.ErrReceivingEndGone)
	require.ErrorIs(t, s.Delete(t.Context(), rt.Notification{Receipt: "r"}), rt.ErrReceivingEndGone)
}

// requireRecovery は、受信先が使えないと報告し、次の Provision で同じ queue からの受信を再開することを確かめます。
// before は、作り直しより先に済むべき呼び出しです。
func requireRecovery(t *testing.T, s *subscription, m subscriptionMocks, before ...*gomock.Call) {
	t.Helper()

	requireNotReady(t, s)

	create := expectProvision(m)
	for _, c := range before {
		create.After(c)
	}
	require.NoError(t, s.Provision(t.Context(), "inst-1"))

	m.sqs.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ any, in *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
			assert.Equal(t, testQueueURL, awssdk.ToString(in.QueueUrl))

			return &sqs.ReceiveMessageOutput{}, nil
		})
	_, err := s.Receive(t.Context(), 1)
	require.NoError(t, err)
}

func expectUnsubscribe(m subscriptionMocks, err error) *gomock.Call {
	return m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{SubscriptionArn: awssdk.String(testSubARN)}).
		Return(&sns.UnsubscribeOutput{}, err)
}

// expectProvision は、Provision が成功する呼び出し列を期待し、queue の作成を返します。
func expectProvision(m subscriptionMocks) *gomock.Call {
	create := m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.AssignableToTypeOf(&sqs.CreateQueueInput{})).
		DoAndReturn(func(_ any, in *sqs.CreateQueueInput, _ ...func(*sqs.Options)) (*sqs.CreateQueueOutput, error) {
			return &sqs.CreateQueueOutput{
				QueueUrl: awssdk.String("http://localhost:4100/000000000000/" + awssdk.ToString(in.QueueName)),
			}, nil
		})
	m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
		Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
	m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.SetQueueAttributesOutput{}, nil)
	m.sns.EXPECT().
		Subscribe(gomock.Any(), gomock.Any()).
		Return(&sns.SubscribeOutput{SubscriptionArn: awssdk.String(testSubARN)}, nil)
	m.sns.EXPECT().
		SetSubscriptionAttributes(gomock.Any(), gomock.Any()).
		Return(&sns.SetSubscriptionAttributesOutput{}, nil)

	return create
}

func TestNewInstanceSubscription(t *testing.T) {
	t.Parallel()

	s, _ := newSubscription(t)
	assert.NotNil(t, s)
}

func TestQueueName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("prefix と instance の識別子を - で繋ぐ", func(t *testing.T) {
			t.Parallel()

			name, err := QueueName("realtime-local", "0123")
			require.NoError(t, err)
			assert.Equal(t, "realtime-local-0123", name)
		})

		t.Run("80 文字ちょうどは通る", func(t *testing.T) {
			t.Parallel()

			_, err := QueueName(strings.Repeat("p", 43), rt.InstanceID(strings.Repeat("i", 36)))
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("81 文字は ErrInvalidQueueName", func(t *testing.T) {
			t.Parallel()

			_, err := QueueName(strings.Repeat("p", 44), rt.InstanceID(strings.Repeat("i", 36)))
			require.ErrorIs(t, err, ErrInvalidQueueName)
		})

		t.Run("空の識別子は ErrInvalidQueueName", func(t *testing.T) {
			t.Parallel()

			_, err := QueueName("realtime-local", "")
			require.ErrorIs(t, err, ErrInvalidQueueName)
		})

		t.Run("使えない文字は ErrInvalidQueueName", func(t *testing.T) {
			t.Parallel()

			_, err := QueueName("realtime.local", "0123")
			require.ErrorIs(t, err, ErrInvalidQueueName)
		})
	})
}

func Test_subscription_Provision(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("queue 作成 → ARN 解決 → 属性設定 → subscribe → RawMessageDelivery の順に呼び、状態を保持する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			gomock.InOrder(
				m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ any, in *sqs.CreateQueueInput, _ ...func(*sqs.Options)) (*sqs.CreateQueueOutput, error) {
						assert.Equal(t, "realtime-test-inst-1", awssdk.ToString(in.QueueName))

						return &sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil
					}),
				m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
					Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil),
				m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ any, in *sqs.SetQueueAttributesInput, _ ...func(*sqs.Options)) (*sqs.SetQueueAttributesOutput, error) {
						assert.Equal(t, testQueueURL, awssdk.ToString(in.QueueUrl))
						assert.Contains(t, in.Attributes["Policy"], testTopicARN)

						return &sqs.SetQueueAttributesOutput{}, nil
					}),
				m.sns.EXPECT().Subscribe(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ any, in *sns.SubscribeInput, _ ...func(*sns.Options)) (*sns.SubscribeOutput, error) {
						assert.Equal(t, testTopicARN, awssdk.ToString(in.TopicArn))
						assert.Equal(t, "sqs", awssdk.ToString(in.Protocol))
						assert.Equal(t, testQueueARN, awssdk.ToString(in.Endpoint))
						assert.True(t, in.ReturnSubscriptionArn)

						return &sns.SubscribeOutput{SubscriptionArn: awssdk.String(testSubARN)}, nil
					}),
				m.sns.EXPECT().SetSubscriptionAttributes(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ any, in *sns.SetSubscriptionAttributesInput, _ ...func(*sns.Options)) (*sns.SetSubscriptionAttributesOutput, error) {
						assert.Equal(t, testSubARN, awssdk.ToString(in.SubscriptionArn))
						assert.Equal(t, "RawMessageDelivery", awssdk.ToString(in.AttributeName))
						assert.Equal(t, "true", awssdk.ToString(in.AttributeValue))

						return &sns.SetSubscriptionAttributesOutput{}, nil
					}),
			)

			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			assert.Equal(t, testQueueURL, s.queueURL)
			assert.Equal(t, testQueueARN, s.queueARN)
			assert.Equal(t, testSubARN, s.subscriptionARN)
		})

		t.Run("同じ instance で再度呼んでも substrate を叩かない", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)

			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
		})

		t.Run("作り直しの巻き戻しがすべて成功した後は、次の Provision で受信を再開する", func(t *testing.T) {
			t.Parallel()

			s, m := failRecreation(t, nil, nil)

			requireRecovery(t, s, m)
		})

		t.Run("作り直しの巻き戻しで解除だけ失敗した後は、解除してから作り直す", func(t *testing.T) {
			t.Parallel()

			s, m := failRecreation(t, errRollback, nil)

			requireRecovery(t, s, m, expectUnsubscribe(m, nil))
		})

		t.Run("作り直しの巻き戻しで queue の削除だけ失敗した後は、空の queue を読み続けずに作り直す", func(t *testing.T) {
			t.Parallel()

			s, m := failRecreation(t, nil, errRollback)

			requireRecovery(t, s, m)
		})

		t.Run("作り直しの巻き戻しが両方失敗した後は、解除してから作り直す", func(t *testing.T) {
			t.Parallel()

			s, m := failRecreation(t, errRollback, errRollback)

			requireRecovery(t, s, m, expectUnsubscribe(m, nil))
		})

		t.Run("最初の Provision が途中で失敗しても、同じ instance でやり直せる", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectRawDeliveryFailure(m)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, errRollback)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

			requireRecovery(t, s, m, expectUnsubscribe(m, nil))
		})

		t.Run("属性が空なら SetQueueAttributes を呼ばない", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.attrs = attributesBuilderMock(t, map[string]string{}, nil)
			m.sqs.EXPECT().
				CreateQueue(gomock.Any(), gomock.Any()).
				Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
			m.sns.EXPECT().
				Subscribe(gomock.Any(), gomock.Any()).
				Return(&sns.SubscribeOutput{SubscriptionArn: awssdk.String(testSubARN)}, nil)
			m.sns.EXPECT().
				SetSubscriptionAttributes(gomock.Any(), gomock.Any()).
				Return(&sns.SetSubscriptionAttributesOutput{}, nil)

			require.NoError(t, s.Provision(t.Context(), "inst-1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の instance で呼ぶと ErrConflict", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))

			require.ErrorIs(t, s.Provision(t.Context(), "inst-2"), apperror.ErrConflict)
		})

		t.Run("queue 名が不正なら substrate を叩かずに ErrInvalidQueueName", func(t *testing.T) {
			t.Parallel()

			s, _ := newSubscription(t)
			require.ErrorIs(t, s.Provision(t.Context(), "bad.id"), ErrInvalidQueueName)
			require.NoError(t, s.Teardown(t.Context()), "何も作っていないので、残骸の疑いは無い")
		})

		t.Run("残った購読を解除できない間は作り直さずに失敗を返し、解除できれば作り直す", func(t *testing.T) {
			t.Parallel()

			s, m := failRecreation(t, errRollback, nil)
			expectUnsubscribe(m, errRollback)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errRollback)

			requireRecovery(t, s, m, expectUnsubscribe(m, &snstypes.NotFoundException{}))
		})

		t.Run("受信先が残っている間は、別の instance で呼ぶと ErrConflict", func(t *testing.T) {
			t.Parallel()

			s, _ := failRecreation(t, nil, errRollback)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-2"), apperror.ErrConflict)
		})

		t.Run("作成の結果が分からない間は、別の instance で呼ぶと ErrConflict", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-2"), apperror.ErrConflict)
		})

		t.Run("片付けた後に取り消し済みの context で作り直しても、AWS への接続を始めずに ErrCanceled を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var dials atomic.Int32
			transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				cancel()

				return nil, errSubstrate
			}}
			clients, err := NewClients(t.Context(), ClientConfig{
				Endpoint: "http://aws.test", Region: "us-east-1", AccessKeyID: "k", SecretAccessKey: "s",
				HTTPClient: &http.Client{Transport: transport},
			})
			require.NoError(t, err)

			s := NewInstanceSubscription(
				clients.SNS, clients.SQS, SubscriptionTarget{TopicARN: testTopicARN, QueuePrefix: "realtime-test"},
				NewQueueAttributes(QueueAttributesInput{TopicARN: testTopicARN}), observability.NewNoopTracerFactory(t),
			)
			require.Error(t, s.Provision(ctx, "inst-1"))
			require.Equal(t, int32(1), dials.Load(), "取り消す前は接続を始める")
			require.ErrorIs(t, s.Teardown(t.Context()), errLeftoverUnconfirmed)

			require.ErrorIs(t, s.Provision(ctx, "inst-1"), apperror.ErrCanceled)
			assert.Equal(t, int32(1), dials.Load())
		})

		t.Run("queue 作成の失敗は ErrUnavailable で、片付ける resource は無い", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), apperror.ErrUnavailable)
			assert.Empty(t, s.queueURL)
		})

		t.Run("ARN が空で返れば ErrUnavailable で、作った queue は削除する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().
				CreateQueue(gomock.Any(), gomock.Any()).
				Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().
				GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{}}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), apperror.ErrUnavailable)
			assert.Empty(t, s.queueURL)
		})

		t.Run("subscribe の失敗は ErrUnavailable で、作った queue は削除する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().
				CreateQueue(gomock.Any(), gomock.Any()).
				Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
			m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.SetQueueAttributesOutput{}, nil)
			m.sns.EXPECT().Subscribe(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), apperror.ErrUnavailable)
		})

		t.Run("戻し（rollback）にも失敗すれば、その失敗も合流して返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{}}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(nil, errRollback)

			err := s.Provision(t.Context(), "inst-1")
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, errRollback, "戻しの失敗も chain に残る")
			assert.Equal(t, testQueueURL, s.queueURL, "消せなかった queue は状態に残る")
		})

		t.Run("RawMessageDelivery の設定に失敗すれば unsubscribe と queue 削除まで戻す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().
				CreateQueue(gomock.Any(), gomock.Any()).
				Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
			m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.SetQueueAttributesOutput{}, nil)
			m.sns.EXPECT().
				Subscribe(gomock.Any(), gomock.Any()).
				Return(&sns.SubscribeOutput{SubscriptionArn: awssdk.String(testSubARN)}, nil)
			m.sns.EXPECT().SetSubscriptionAttributes(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(&sns.UnsubscribeOutput{}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), apperror.ErrUnavailable)
			assert.Empty(t, s.subscriptionARN)
		})

		t.Run("ARN の解決が拒否されれば ErrUnavailable で、作った queue は削除する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), apperror.ErrUnavailable)
			assert.Empty(t, s.queueURL)
		})

		t.Run("属性設定が拒否されれば ErrUnavailable で、作った queue は削除する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
			m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), apperror.ErrUnavailable)
			assert.Empty(t, s.queueURL)
		})
	})
}

func Test_subscription_Receive(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("long polling で受け、種別ごとに復元する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))

			m.sqs.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, in *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
					assert.Equal(t, testQueueURL, awssdk.ToString(in.QueueUrl))
					assert.Equal(t, int32(5), in.MaxNumberOfMessages)
					assert.Equal(t, int32(20), in.WaitTimeSeconds)
					assert.Equal(t, []string{"All"}, in.MessageAttributeNames)

					return &sqs.ReceiveMessageOutput{Messages: []sqstypes.Message{
						message("wakeup", `{"eventId":"e1","streamId":"s1","sequence":"3"}`),
						message("", `{}`),
					}}, nil
				})

			got, err := s.Receive(t.Context(), 5)
			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, rt.KindWakeup, got[0].Kind)
			assert.Equal(t, rt.Sequence(3), got[0].Wakeup.Sequence)
			assert.Empty(t, got[1].Kind)
			assert.Equal(t, "receipt-1", got[1].Receipt)
		})

		t.Run("limit は SQS の上限 10 に丸める", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))

			m.sqs.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, in *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
					assert.Equal(t, int32(10), in.MaxNumberOfMessages)

					return &sqs.ReceiveMessageOutput{}, nil
				}).
				Times(2)

			_, err := s.Receive(t.Context(), 100)
			require.NoError(t, err)
			_, err = s.Receive(t.Context(), 0)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未 provision なら ErrReceivingEndGone（作り直しの対象になる）", func(t *testing.T) {
			t.Parallel()

			s, _ := newSubscription(t)
			_, err := s.Receive(t.Context(), 1)
			// 素の ErrUnavailable へ退行すると engine の repairIfGone が発火せず、
			// 作り直しに失敗した次の周回が復旧の対象から外れて受信が永久に止まる。
			require.ErrorIs(t, err, rt.ErrReceivingEndGone)
		})

		t.Run("substrate の失敗は ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			m.sqs.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			_, err := s.Receive(t.Context(), 1)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func Test_subscription_Delete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Receipt を receipt handle として削除する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			m.sqs.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ any, in *sqs.DeleteMessageInput, _ ...func(*sqs.Options)) (*sqs.DeleteMessageOutput, error) {
					assert.Equal(t, testQueueURL, awssdk.ToString(in.QueueUrl))
					assert.Equal(t, "r-9", awssdk.ToString(in.ReceiptHandle))

					return &sqs.DeleteMessageOutput{}, nil
				})

			require.NoError(t, s.Delete(t.Context(), rt.Notification{Receipt: "r-9"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未 provision なら ErrReceivingEndGone（作り直しの対象になる）", func(t *testing.T) {
			t.Parallel()

			s, _ := newSubscription(t)
			require.ErrorIs(t, s.Delete(t.Context(), rt.Notification{Receipt: "r"}), rt.ErrReceivingEndGone)
		})

		t.Run("substrate の失敗は ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			m.sqs.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, s.Delete(t.Context(), rt.Notification{Receipt: "r"}), apperror.ErrUnavailable)
		})
	})
}

func Test_subscription_Teardown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("unsubscribe → queue 削除の順で片付け、状態を空に戻す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			gomock.InOrder(
				m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ any, in *sns.UnsubscribeInput, _ ...func(*sns.Options)) (*sns.UnsubscribeOutput, error) {
						assert.Equal(t, testSubARN, awssdk.ToString(in.SubscriptionArn))

						return &sns.UnsubscribeOutput{}, nil
					}),
				m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ any, in *sqs.DeleteQueueInput, _ ...func(*sqs.Options)) (*sqs.DeleteQueueOutput, error) {
						assert.Equal(t, testQueueURL, awssdk.ToString(in.QueueUrl))

						return &sqs.DeleteQueueOutput{}, nil
					}),
			)

			require.NoError(t, s.Teardown(t.Context()))
			assert.Empty(t, s.subscriptionARN)
			assert.Empty(t, s.queueURL)
			assert.Empty(t, s.instanceID)
			requireNotReady(t, s)
		})

		t.Run("queue が外から消された後でも、購読を解除する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			require.ErrorIs(t, s.classifyReceivingEnd(&sqstypes.QueueDoesNotExist{}, "receive notifications"), rt.ErrReceivingEndGone)
			expectUnsubscribe(m, nil)

			require.NoError(t, s.Teardown(t.Context()))
		})

		t.Run("結果が分からない失敗の後に Provision が成功していれば、片付けて成功を返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(&sns.UnsubscribeOutput{}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.NoError(t, s.Teardown(t.Context()))
		})

		t.Run("作成の結果が分かっている失敗なら、片付けた後は成功を返す", func(t *testing.T) {
			t.Parallel()

			s, _ := failRecreation(t, nil, nil)

			require.NoError(t, s.Teardown(t.Context()))
		})

		t.Run("未 provision なら何もしない", func(t *testing.T) {
			t.Parallel()

			s, _ := newSubscription(t)
			require.NoError(t, s.Teardown(t.Context()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("queue 作成の結果が分からなければ、片付ける相手が無くても失敗を返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

			require.ErrorIs(t, s.Teardown(t.Context()), errLeftoverUnconfirmed)
		})

		t.Run("購読の結果が分からなければ、queue を消せていても失敗を返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
			m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.SetQueueAttributesOutput{}, nil)
			m.sns.EXPECT().Subscribe(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

			require.ErrorIs(t, s.Teardown(t.Context()), errLeftoverUnconfirmed)
		})

		t.Run("結果が分からない作り直しの後、別の失敗を挟んで停止しても、両方の失敗を返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			s.invalidate()
			expectUnsubscribe(m, nil)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

			expectRawDeliveryFailure(m)
			expectUnsubscribe(m, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(nil, errRollback).Times(2)
			require.ErrorIs(t, s.Provision(t.Context(), "inst-1"), errSubstrate)

			err := s.Teardown(t.Context())
			require.ErrorIs(t, err, errLeftoverUnconfirmed)
			require.ErrorIs(t, err, errRollback)
		})

		t.Run("unsubscribe が失敗しても queue 削除は試み、失敗をまとめて返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			err := s.Teardown(t.Context())
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, testSubARN, s.subscriptionARN, "失敗した分は残し、orphan cleanup が辿れるようにする")
			assert.Empty(t, s.queueURL)
		})
	})
}

func Test_subscription_currentQueueURL(t *testing.T) {
	t.Parallel()

	s, _ := newSubscription(t)
	_, err := s.currentQueueURL()
	// 「まだ作っていない」と「作った後に消された」を同じ sentinel に畳むのが、ループを修復可能に保つ要点。
	require.ErrorIs(t, err, rt.ErrReceivingEndGone)

	s.queueURL = testQueueURL
	_, err = s.currentQueueURL()
	require.ErrorIs(t, err, rt.ErrReceivingEndGone, "準備が終わっていない queue は渡さない")

	s.ready = true
	url, err := s.currentQueueURL()
	require.NoError(t, err)
	assert.Equal(t, testQueueURL, url)
}

func Test_subscription_provision(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("queue の URL と ARN と subscription の ARN を状態に保持する", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)

			require.NoError(t, s.provision(t.Context(), "realtime-test-inst-1"))
			assert.Equal(t, "http://localhost:4100/000000000000/realtime-test-inst-1", s.queueURL)
			assert.Equal(t, testQueueARN, s.queueARN)
			assert.Equal(t, testSubARN, s.subscriptionARN)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("属性の組み立てに失敗すればその失敗を返し、queue の状態は残る", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.attrs = attributesBuilderMock(t, nil, errSubstrate)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)

			require.ErrorIs(t, s.provision(t.Context(), "realtime-test-inst-1"), errSubstrate)
			assert.Equal(t, testQueueURL, s.queueURL)
		})

		t.Run("subscribe が空の ARN を返せば ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().GetQueueAttributes(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueAttributesOutput{Attributes: map[string]string{"QueueArn": testQueueARN}}, nil)
			m.sqs.EXPECT().SetQueueAttributes(gomock.Any(), gomock.Any()).Return(&sqs.SetQueueAttributesOutput{}, nil)
			m.sns.EXPECT().Subscribe(gomock.Any(), gomock.Any()).Return(&sns.SubscribeOutput{}, nil)

			require.ErrorIs(t, s.provision(t.Context(), "realtime-test-inst-1"), apperror.ErrUnavailable)
			assert.True(t, s.unconfirmed)
		})

		t.Run("queue の作成が空の URL を返せば ErrUnavailable で、覚えている URL は上書きしない", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.queueURL = testQueueURL
			m.sqs.EXPECT().CreateQueue(gomock.Any(), gomock.Any()).Return(&sqs.CreateQueueOutput{}, nil)

			require.ErrorIs(t, s.provision(t.Context(), "realtime-test-inst-1"), apperror.ErrUnavailable)
			assert.True(t, s.unconfirmed)
			assert.Equal(t, testQueueURL, s.queueURL)
		})
	})
}

func Test_subscription_teardown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も作っていなければ substrate を叩かずに nil", func(t *testing.T) {
			t.Parallel()

			s, _ := newSubscription(t)
			require.NoError(t, s.teardown(t.Context()))
		})

		t.Run("queue だけ残っていれば削除だけ行う", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.queueURL, s.queueARN = testQueueURL, testQueueARN
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.NoError(t, s.teardown(t.Context()))
			assert.Empty(t, s.queueURL)
			assert.Empty(t, s.queueARN)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("queue の削除に失敗すれば URL を残して ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.queueURL = testQueueURL
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, s.teardown(t.Context()), apperror.ErrUnavailable)
			assert.Equal(t, testQueueURL, s.queueURL)
		})
	})
}

func Test_subscription_unsubscribe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購読が無ければ substrate を叩かない", func(t *testing.T) {
			t.Parallel()

			s, _ := newSubscription(t)
			require.NoError(t, s.unsubscribe(t.Context()))
		})

		t.Run("既に無い購読は、解除できたものとして扱う", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.subscriptionARN = testSubARN
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, &snstypes.NotFoundException{})

			require.NoError(t, s.unsubscribe(t.Context()))
			assert.Empty(t, s.subscriptionARN)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解除に失敗すれば ARN を残して ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			s.subscriptionARN = testSubARN
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, s.unsubscribe(t.Context()), apperror.ErrUnavailable)
			assert.Equal(t, testSubARN, s.subscriptionARN)
		})
	})
}

func Test_subscriptionGone(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型付きの NotFoundException は、既に無いと判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, subscriptionGone(&snstypes.NotFoundException{}))
		})

		t.Run("GoAWS のエラーコードは、既に無いと判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, subscriptionGone(&smithy.GenericAPIError{Code: "AWS.SimpleNotificationService.NonExistentSubscription"}))
		})

		t.Run("ほかのエラーコードは、既に無いと判定しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, subscriptionGone(&smithy.GenericAPIError{Code: "AuthorizationError"}))
		})
	})
}

func Test_subscription_classifyReceivingEnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信先が消えていればキャッシュを捨てて ErrReceivingEndGone を返す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))

			err := s.classifyReceivingEnd(&sqstypes.QueueDoesNotExist{}, "receive notifications")
			require.ErrorIs(t, err, rt.ErrReceivingEndGone)
			assert.Empty(t, s.queueURL)
		})

		t.Run("受信先の消失でない失敗ではキャッシュを残す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))

			err := s.classifyReceivingEnd(errSubstrate, "receive notifications")
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, rt.ErrReceivingEndGone)
			assert.Equal(t, testQueueURL, s.queueURL)
		})
	})
}

func Test_subscription_invalidate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("queue の識別子と準備完了を取り消し、購読の識別子は残す", func(t *testing.T) {
			t.Parallel()

			s, m := newSubscription(t)
			expectProvision(m)
			require.NoError(t, s.Provision(t.Context(), "inst-1"))

			s.invalidate()

			assert.Empty(t, s.queueURL)
			assert.Empty(t, s.queueARN)
			assert.Equal(t, testSubARN, s.subscriptionARN)
			assert.False(t, s.ready)
		})
	})
}

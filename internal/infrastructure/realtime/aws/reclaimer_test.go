package aws

import (
	"context"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	mock_aws "go-boilerplate/internal/infrastructure/realtime/aws/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"
)

// orphanQueueName は、テストの instance 識別子から作られる queue の名前です。
const orphanQueueName = "realtime-test-inst-1"

func newReclaimer(t *testing.T) (*reclaimer, subscriptionMocks) {
	t.Helper()

	ctrl := gomock.NewController(t)
	m := subscriptionMocks{sns: mock_aws.NewMockSNSAPI(ctrl), sqs: mock_aws.NewMockSQSAPI(ctrl)}
	r, ok := NewOrphanReclaimer(
		m.sns, m.sqs, SubscriptionTarget{TopicARN: testTopicARN, QueuePrefix: "realtime-test"},
		observability.NewNoopTracerFactory(t),
	).(*reclaimer)
	require.True(t, ok)

	return r, m
}

// subscriptionPage は、ListSubscriptionsByTopic の 1 ページ分の応答を作ります。
func subscriptionPage(next string, endpoints ...string) *sns.ListSubscriptionsByTopicOutput {
	out := &sns.ListSubscriptionsByTopicOutput{}
	for i, e := range endpoints {
		out.Subscriptions = append(out.Subscriptions, snstypes.Subscription{
			Endpoint:        awssdk.String(e),
			SubscriptionArn: awssdk.String(testTopicARN + ":sub-" + string(rune('a'+i))),
		})
	}

	if next != "" {
		out.NextToken = awssdk.String(next)
	}

	return out
}

func TestNewOrphanReclaimer(t *testing.T) {
	t.Parallel()

	r, _ := newReclaimer(t)
	assert.NotNil(t, r)
}

func Test_reclaimer_Reclaim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を最後まで読み、受信先を削除してから登録を解除する", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
					Return(subscriptionPage("page-2", testQueueARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
					Return(subscriptionPage(""), nil),
				m.sqs.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).
					Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil),
				m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil),
				m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{
					SubscriptionArn: awssdk.String(testTopicARN + ":sub-a"),
				}).Return(&sns.UnsubscribeOutput{}, nil),
			)

			require.NoError(t, r.Reclaim(t.Context(), "inst-1"))
		})

		t.Run("QueuePrefix を変えた後でも、登録が持つ実際の名前から旧世代の残骸へ届く", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			// 旧 prefix で作られた受信先。設定から導ける名前（realtime-test-inst-1）とは一致しない。
			oldARN := "arn:aws:sqs:us-east-1:000000000000:realtime-old-inst-1"
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
				Return(subscriptionPage("", oldARN), nil)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(&sns.UnsubscribeOutput{}, nil)

			// 旧名と現設定の名前の両方を試す。旧名は実在し、現設定の名前は実在しない。
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String("realtime-old-inst-1"),
			}).Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String(orphanQueueName),
			}).Return(nil, &sqstypes.QueueDoesNotExist{})

			require.NoError(t, r.Reclaim(t.Context(), "inst-1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録の解除に失敗しても残りを試み、失敗をまとめて返す", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			errSecond := xerrors.New("second unsubscribe failed")
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
				Return(subscriptionPage("", testQueueARN, testQueueARN), nil)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{
				SubscriptionArn: awssdk.String(testTopicARN + ":sub-a"),
			}).Return(nil, errSubstrate)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{
				SubscriptionArn: awssdk.String(testTopicARN + ":sub-b"),
			}).Return(nil, errSecond)

			err := r.Reclaim(t.Context(), "inst-1")
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, errSubstrate)
			require.ErrorIs(t, err, errSecond)
		})

		t.Run("削除できなかった受信先の登録だけを残し、ほかの登録は解除する", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			oldARN := "arn:aws:sqs:us-east-1:000000000000:realtime-old-inst-1"
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
				Return(subscriptionPage("", oldARN, testQueueARN), nil)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String("realtime-old-inst-1"),
			}).Return(nil, errSubstrate)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String(orphanQueueName),
			}).Return(nil, &sqstypes.QueueDoesNotExist{})
			m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{
				SubscriptionArn: awssdk.String(testTopicARN + ":sub-b"),
			}).Return(&sns.UnsubscribeOutput{}, nil)

			require.ErrorIs(t, r.Reclaim(t.Context(), "inst-1"), errSubstrate)
		})

		t.Run("一覧が進まなくても見つけた分の片付けは試み、一覧と片付けの両方の失敗を返す", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			oldARN := "arn:aws:sqs:us-east-1:000000000000:realtime-old-inst-1"
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
					Return(subscriptionPage("page-2", oldARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
					Return(subscriptionPage("page-2"), nil),
			)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String("realtime-old-inst-1"),
			}).Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), &sqs.DeleteQueueInput{
				QueueUrl: awssdk.String(testQueueURL),
			}).Return(&sqs.DeleteQueueOutput{}, nil)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String(orphanQueueName),
			}).Return(nil, &sqstypes.QueueDoesNotExist{})
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			err := r.Reclaim(t.Context(), "inst-1")
			require.ErrorIs(t, err, errListingStalled)
			require.ErrorIs(t, err, errSubstrate)
		})

		t.Run("登録の一覧が引けなくても、設定から導ける受信先の削除は試みる", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String(orphanQueueName),
			}).Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(&sqs.DeleteQueueOutput{}, nil)

			require.ErrorIs(t, r.Reclaim(t.Context(), "inst-1"), apperror.ErrUnavailable)
		})

		t.Run("queue 名の規則を満たさない識別子は substrate を呼ばずに止まる", func(t *testing.T) {
			t.Parallel()

			r, _ := newReclaimer(t)

			require.ErrorIs(t, r.Reclaim(t.Context(), "inst/1"), ErrInvalidQueueName)
		})
	})
}

func Test_reclaimer_listSubscriptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の instance の受信先を指す登録だけを返す", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			other := "arn:aws:sqs:us-east-1:000000000000:realtime-test-inst-2"
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
				Return(subscriptionPage("", other, testQueueARN), nil)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.NoError(t, err)
			// 別 instance の受信先が混ざると、Reclaim が生きている instance の queue を消しにいく。
			assert.Equal(t, []orphanSubscription{{arn: testTopicARN + ":sub-b", queue: orphanQueueName}}, found)
		})

		t.Run("続きのページを最後まで辿る", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			last := subscriptionPage("", testQueueARN)
			last.Subscriptions[0].SubscriptionArn = awssdk.String(testSubARN)
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN),
				}).Return(subscriptionPage("page-2", testQueueARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-2"),
				}).Return(subscriptionPage("page-3"), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-3"),
				}).Return(last, nil),
			)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.NoError(t, err)
			assert.ElementsMatch(t, []orphanSubscription{
				{arn: testTopicARN + ":sub-a", queue: orphanQueueName},
				{arn: testSubARN, queue: orphanQueueName},
			}, found)
		})

		t.Run("空の NextToken も終端として扱う", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			empty := &sns.ListSubscriptionsByTopicOutput{NextToken: awssdk.String("")}
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).Return(empty, nil).Times(1)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.NoError(t, err)
			assert.Empty(t, found)
		})

		t.Run("確認待ちの登録も返す", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).Return(
				&sns.ListSubscriptionsByTopicOutput{Subscriptions: []snstypes.Subscription{{
					Endpoint:        awssdk.String(testQueueARN),
					SubscriptionArn: awssdk.String("PendingConfirmation"),
				}}}, nil,
			)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.NoError(t, err)
			// 解除できなくても、削除の候補には要る（載せないと孤児化した受信先が永久に残る）。
			assert.Equal(t, []orphanSubscription{{arn: "PendingConfirmation", queue: orphanQueueName}}, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中のページで失敗したら、それまでに見つけた登録も返す", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN),
				}).Return(subscriptionPage("page-2", testQueueARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-2"),
				}).Return(nil, errSubstrate),
			)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, errSubstrate)
			assert.Equal(t, []orphanSubscription{{arn: testTopicARN + ":sub-a", queue: orphanQueueName}}, found)
		})

		t.Run("続きの位置が同じままなら、見つけた登録を返して止まる", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN),
				}).Return(subscriptionPage("page-2", testQueueARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-2"),
				}).Return(subscriptionPage("page-2"), nil),
			)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.ErrorIs(t, err, errListingStalled)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, []orphanSubscription{{arn: testTopicARN + ":sub-a", queue: orphanQueueName}}, found)
		})

		t.Run("続きの位置が前に使った位置へ戻っても止まる", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN),
				}).Return(subscriptionPage("page-2", testQueueARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-2"),
				}).Return(subscriptionPage("page-3"), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-3"),
				}).Return(subscriptionPage("page-2"), nil),
			)

			found, err := r.listSubscriptions(t.Context(), "inst-1")
			require.ErrorIs(t, err, errListingStalled)
			assert.Equal(t, []orphanSubscription{{arn: testTopicARN + ":sub-a", queue: orphanQueueName}}, found)
		})

		t.Run("続きを読む間に取り消されたら ErrCanceled で、進まない場合とは区別できる", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			gomock.InOrder(
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN),
				}).Return(subscriptionPage("page-2", testQueueARN), nil),
				m.sns.EXPECT().ListSubscriptionsByTopic(gomock.Any(), &sns.ListSubscriptionsByTopicInput{
					TopicArn: awssdk.String(testTopicARN), NextToken: awssdk.String("page-2"),
				}).Return(nil, context.Canceled),
			)

			_, err := r.listSubscriptions(t.Context(), "inst-1")
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, errListingStalled)
		})
	})
}

func Test_reclaimer_unsubscribe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録を解除する", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), &sns.UnsubscribeInput{SubscriptionArn: awssdk.String(testSubARN)}).
				Return(&sns.UnsubscribeOutput{}, nil)

			require.NoError(t, r.unsubscribe(t.Context(), testSubARN))
		})

		t.Run("既に無い登録は成功として扱う", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, &snstypes.NotFoundException{})

			require.NoError(t, r.unsubscribe(t.Context(), testSubARN))
		})

		t.Run("確認待ちの登録は解除を試みない", func(t *testing.T) {
			t.Parallel()

			r, _ := newReclaimer(t)

			require.NoError(t, r.unsubscribe(t.Context(), "PendingConfirmation"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解除に失敗したら ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sns.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, r.unsubscribe(t.Context(), testSubARN), apperror.ErrUnavailable)
		})
	})
}

func Test_reclaimer_deleteQueue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前から URL を引いて削除する", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), &sqs.GetQueueUrlInput{
				QueueName: awssdk.String(orphanQueueName),
			}).Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), &sqs.DeleteQueueInput{
				QueueUrl: awssdk.String(testQueueURL),
			}).Return(&sqs.DeleteQueueOutput{}, nil)

			require.NoError(t, r.deleteQueue(t.Context(), orphanQueueName))
		})

		t.Run("受信先が既に無ければ成功として扱う", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).Return(nil, &sqstypes.QueueDoesNotExist{})

			require.NoError(t, r.deleteQueue(t.Context(), orphanQueueName))
		})

		t.Run("URL を引いた後に消えていても成功として扱う", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(nil, &sqstypes.QueueDoesNotExist{})

			require.NoError(t, r.deleteQueue(t.Context(), orphanQueueName))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URL の解決に失敗したら削除を試みない", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, r.deleteQueue(t.Context(), orphanQueueName), apperror.ErrUnavailable)
		})

		t.Run("削除の失敗は返す", func(t *testing.T) {
			t.Parallel()

			r, m := newReclaimer(t)
			m.sqs.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).
				Return(&sqs.GetQueueUrlOutput{QueueUrl: awssdk.String(testQueueURL)}, nil)
			m.sqs.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(nil, errSubstrate)

			require.ErrorIs(t, r.deleteQueue(t.Context(), orphanQueueName), apperror.ErrUnavailable)
		})
	})
}

func Test_queueNameFromEndpoint(t *testing.T) {
	t.Parallel()

	assert.Equal(t, orphanQueueName, queueNameFromEndpoint(testQueueARN))
	assert.Empty(t, queueNameFromEndpoint("no-colon"))
	assert.Empty(t, queueNameFromEndpoint("arn:aws:sqs:us-east-1:000000000000:"))
	assert.Empty(t, queueNameFromEndpoint(""))
}

func Test_queueBelongsTo(t *testing.T) {
	t.Parallel()

	assert.True(t, queueBelongsTo(orphanQueueName, "inst-1"))
	// prefix を変えた後の旧世代の残骸にも、識別子の側で引き当てられる。
	assert.True(t, queueBelongsTo("realtime-old-inst-1", "inst-1"))
	// 前方一致では取り違える組み合わせ（識別子が別 instance の接頭辞になっている）を弾く。
	assert.False(t, queueBelongsTo("realtime-test-inst-11", "inst-1"))
	assert.False(t, queueBelongsTo("realtime-test-other", "inst-1"))
	assert.False(t, queueBelongsTo("", "inst-1"))
}

func Test_candidateQueues(t *testing.T) {
	t.Parallel()

	// 設定から導ける名前は必ず候補に入り、重複は畳まれ、順序は決まる。
	assert.Equal(t, []string{"a", "b"}, candidateQueues("b", []orphanSubscription{{queue: "a"}, {queue: "a"}}))
	assert.Equal(t, []string{orphanQueueName}, candidateQueues(orphanQueueName, nil))
}

func Test_isUnsubscribable(t *testing.T) {
	t.Parallel()

	assert.True(t, isUnsubscribable(testSubARN))
	assert.False(t, isUnsubscribable("PendingConfirmation"))
	assert.False(t, isUnsubscribable(""))
}

func Test_queueGone(t *testing.T) {
	t.Parallel()

	assert.True(t, queueGone(&sqstypes.QueueDoesNotExist{}))
	assert.False(t, queueGone(errSubstrate))
	assert.False(t, queueGone(nil))
}

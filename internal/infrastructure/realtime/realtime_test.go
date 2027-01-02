package realtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/awsclient"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
)

const testTopicARN = "arn:aws:sns:us-east-1:000000000000:topic"

func testClients(t *testing.T) Clients {
	t.Helper()

	c, err := NewClients(
		t.Context(),
		ClientConfig{Endpoint: "http://localhost:4100", Region: "us-east-1", AccessKeyID: "k", SecretAccessKey: "s"},
	)
	require.NoError(t, err)

	return c
}

func TestNewClients(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		c := testClients(t)
		assert.NotNil(t, c.SNS)
		assert.NotNil(t, c.SQS)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		_, err := NewClients(t.Context(), ClientConfig{Region: "us-east-1", SecretAccessKey: "s"})
		require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
	})
}

func TestNewPublisher(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	assert.NotNil(
		t,
		NewPublisher(
			mock_realtime.NewMockEventLogStore(ctrl),
			testClients(t),
			testTopicARN,
			observability.NewNoopTracerFactory(t),
			otelmetrics.NewNoopRealtimeMetrics(t),
		),
	)
}

func TestNewRevocationNotifier(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, NewRevocationNotifier(testClients(t), testTopicARN, observability.NewNoopTracerFactory(t)))
}

func TestNewInstanceSubscription(t *testing.T) {
	t.Parallel()

	assert.NotNil(
		t,
		NewInstanceSubscription(
			testClients(t), SubscriptionTarget{TopicARN: testTopicARN, QueuePrefix: "realtime-test"},
			NewQueueAttributes(QueueAttributesInput{TopicARN: testTopicARN}), observability.NewNoopTracerFactory(t),
		),
	)
}

func TestNewQueueAttributes(t *testing.T) {
	t.Parallel()

	attrs, err := NewQueueAttributes(QueueAttributesInput{TopicARN: testTopicARN, DLQARN: "arn:dlq"}).Build("arn:q")
	require.NoError(t, err)
	assert.Contains(t, attrs, "Policy")
	assert.Contains(t, attrs, "RedrivePolicy")
}

func TestNewEmulatorQueueAttributes(t *testing.T) {
	t.Parallel()

	attrs, err := NewEmulatorQueueAttributes().Build("arn:q")
	require.NoError(t, err)
	assert.NotContains(t, attrs, "Policy")
	assert.Contains(t, attrs, "VisibilityTimeout")
}

func TestEnsureTopic(t *testing.T) {
	t.Parallel()

	// 実 substrate への往復は contract test（testkit.CreateTopic）が担う。ここは facade が ctx と client を aws 側へ渡し、
	// その失敗が正規化されて戻ることだけを見る。
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := EnsureTopic(ctx, testClients(t), "t")
	require.ErrorIs(t, err, apperror.ErrCanceled)
}

func TestNewOrphanReclaimer(t *testing.T) {
	t.Parallel()

	assert.NotNil(
		t,
		NewOrphanReclaimer(
			testClients(t), SubscriptionTarget{TopicARN: testTopicARN, QueuePrefix: "realtime-test"},
			observability.NewNoopTracerFactory(t),
		),
	)
}

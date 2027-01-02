package aws

import (
	"testing"

	"github.com/stretchr/testify/require"

	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

// newContractClients は、endpoint だけを向くクライアントを返します。
func newContractClients(t *testing.T, endpoint string) Clients {
	t.Helper()

	clients, err := NewClients(t.Context(), ClientConfig{
		Endpoint: endpoint, Region: "us-east-1", AccessKeyID: "dummy-key", SecretAccessKey: "dummy-secret",
		HTTPClient: otelhttpclient.NewDisabledOutboundHTTPClient(true),
	})
	require.NoError(t, err)
	return clients
}

func TestErrorTextContract(t *testing.T) {
	t.Parallel()

	awskit.CheckErrorText(t, awskit.QueryErrorBody, func(t *testing.T, endpoint string) error {
		t.Helper()

		clients := newContractClients(t, endpoint)
		notifier := NewRevocationNotifier(clients.SNS, "arn:aws:sns:us-east-1:000000000000:topic", observability.NewNoopTracerFactory(t))
		return notifier.NotifyRevoked(t.Context(), "subject", rt.StreamID("destination"))
	})
	awskit.CheckErrorText(t, awskit.JSONErrorBody, func(t *testing.T, endpoint string) error {
		t.Helper()

		clients := newContractClients(t, endpoint)
		subscription := NewInstanceSubscription(
			clients.SNS, clients.SQS, SubscriptionTarget{TopicARN: testTopicARN, QueuePrefix: "realtime-test"},
			NewQueueAttributes(QueueAttributesInput{TopicARN: testTopicARN}), observability.NewNoopTracerFactory(t),
		)
		return subscription.Provision(t.Context(), "instance")
	})
}

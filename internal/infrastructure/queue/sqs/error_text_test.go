package sqs

import (
	"testing"

	"github.com/stretchr/testify/require"

	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	boundary "go-boilerplate/internal/usecase/boundary/publisher"
)

func TestErrorTextContract(t *testing.T) {
	t.Parallel()

	awskit.CheckErrorText(t, awskit.JSONErrorBody, func(t *testing.T, endpoint string) error {
		t.Helper()

		client, err := NewClient(t.Context(), staticClientConfig(ClientConfig{
			Endpoint: endpoint, Region: "us-east-1", HTTPClient: otelhttpclient.NewDisabledOutboundHTTPClient(true),
		}))
		require.NoError(t, err)
		publisher := NewPublisher(client, PublisherConfig{QueueURL: endpoint + "/queue"}, observability.NewNoopTracerFactory(t))
		return publisher.Publish(t.Context(), boundary.Message{EventType: "sample.v1", Payload: []byte(`{}`)})
	})
}

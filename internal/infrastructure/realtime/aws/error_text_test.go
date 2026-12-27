package aws

import (
	"testing"

	"github.com/stretchr/testify/require"

	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

func TestErrorTextContract(t *testing.T) {
	t.Parallel()

	awskit.CheckErrorText(t, awskit.QueryErrorBody, func(t *testing.T, endpoint string) error {
		t.Helper()

		clients, err := NewClients(t.Context(), ClientConfig{
			Endpoint: endpoint, Region: "us-east-1", AccessKeyID: "dummy-key", SecretAccessKey: "dummy-secret",
			HTTPClient: otelhttpclient.NewDisabledOutboundHTTPClient(true),
		})
		require.NoError(t, err)
		notifier := NewRevocationNotifier(clients.SNS, "arn:aws:sns:us-east-1:000000000000:topic", observability.NewNoopTracerFactory(t))
		return notifier.NotifyRevoked(t.Context(), "subject", rt.StreamID("destination"))
	})
}

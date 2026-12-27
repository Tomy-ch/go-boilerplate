package dynamodbclient

import (
	"testing"

	"github.com/stretchr/testify/require"

	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
)

func TestErrorTextContract(t *testing.T) {
	t.Parallel()

	awskit.CheckErrorText(t, awskit.JSONErrorBody, func(t *testing.T, endpoint string) error {
		t.Helper()

		client, err := New(t.Context(), Config{
			Endpoint: endpoint, Region: "us-east-1", AccessKeyID: "dummy-key", SecretAccessKey: "dummy-secret",
			HTTPClient: otelhttpclient.NewDisabledOutboundHTTPClient(true),
		})
		require.NoError(t, err)
		return EnsureTable(t.Context(), client, TableSpec{Name: "sample"})
	})
}

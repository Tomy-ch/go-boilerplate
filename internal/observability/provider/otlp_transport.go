package provider

import (
	"strings"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	exportTimeout      = 10 * time.Second
	grpcCompressorNone = "none"
)

func grpcCredentials(endpoint string) credentials.TransportCredentials {
	if strings.HasPrefix(endpoint, "https://") {
		return credentials.NewTLS(nil)
	}

	return insecure.NewCredentials()
}

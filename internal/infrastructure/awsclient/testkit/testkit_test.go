package testkit

import (
	"io"
	"net"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/infrastructure/awsclient"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/pkg/xerrors"
)

func resolve(t *testing.T) aws.Config {
	t.Helper()

	cfg, err := awsclient.Resolve(t.Context(), awsclient.Config{
		Region:          "us-east-1",
		AccessKeyID:     "dummy-key",
		SecretAccessKey: "dummy-secret",
		HTTPClient:      otelhttpclient.NewDisabledOutboundHTTPClient(true),
	})
	require.NoError(t, err)
	return cfg
}

func receive(t *testing.T, endpoint string) error {
	t.Helper()

	client := sqs.NewFromConfig(resolve(t), func(o *sqs.Options) { o.BaseEndpoint = aws.String(endpoint) })
	_, err := client.ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{QueueUrl: aws.String(endpoint + "/queue")})
	return err
}

func publish(t *testing.T, endpoint string) error {
	t.Helper()

	client := sns.NewFromConfig(resolve(t), func(o *sns.Options) { o.BaseEndpoint = aws.String(endpoint) })
	_, err := client.Publish(t.Context(), &sns.PublishInput{Message: aws.String("body")})
	return err
}

func list(t *testing.T, endpoint string) error {
	t.Helper()

	client := s3.NewFromConfig(resolve(t), func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})
	_, err := client.ListObjectsV2(t.Context(), &s3.ListObjectsV2Input{Bucket: aws.String("bucket")})
	return err
}

func TestNewServer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SDK がそのまま返すエラーには、説明の文の印が入る", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, receive(t, NewServer(t, ErrorResponse(JSONErrorBody)).URL), Mark)
			require.ErrorContains(t, publish(t, NewServer(t, ErrorResponse(QueryErrorBody)).URL), Mark)
			require.ErrorContains(t, list(t, NewServer(t, ErrorResponse(RESTErrorBody)).URL), Mark)
		})

		t.Run("SDK 既定の client が返すエラーには、読めない応答の印が入る", func(t *testing.T) {
			t.Parallel()

			for _, response := range []string{MalformedResponse, MalformedTrailer} {
				endpoint := NewServer(t, response).URL
				client := sqs.NewFromConfig(resolve(t), func(o *sqs.Options) {
					o.BaseEndpoint = aws.String(endpoint)
					o.HTTPClient = awshttp.NewBuildableClient()
				})

				_, err := client.ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{QueueUrl: aws.String(endpoint + "/queue")})

				require.ErrorContains(t, err, Mark)
			}
		})
	})
}

func TestServer_Requests(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取った要求の数を返す", func(t *testing.T) {
			t.Parallel()

			server := NewServer(t, ErrorResponse(JSONErrorBody))
			require.Zero(t, server.Requests())

			require.Error(t, receive(t, server.URL))

			assert.Equal(t, 1, server.Requests())
		})
	})
}

func TestServer_answer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文まで読んでから、応答を書いて接続を切る", func(t *testing.T) {
			t.Parallel()

			client, conn := net.Pipe()
			server := &Server{}
			go server.answer(conn, "response")

			_, err := io.WriteString(client, "POST / HTTP/1.1\r\nContent-Length: 4\r\n\r\nbody")
			require.NoError(t, err)
			got, err := io.ReadAll(client)

			require.NoError(t, err)
			assert.Equal(t, "response", string(got))
			assert.Equal(t, 1, server.Requests())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ヘッダの途中で切れた接続は、要求として数えない", func(t *testing.T) {
			t.Parallel()

			client, conn := net.Pipe()
			server := &Server{}
			done := make(chan struct{})
			go func() {
				defer close(done)
				server.answer(conn, "response")
			}()

			_, err := io.WriteString(client, "POST / HTTP/1.1\r\n")
			require.NoError(t, err)
			require.NoError(t, client.Close())
			<-done

			assert.Zero(t, server.Requests())
		})
	})
}

func TestErrorResponse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文の長さを付けた 403 の応答を返す", func(t *testing.T) {
			t.Parallel()

			got := ErrorResponse("body")

			assert.True(t, strings.HasPrefix(got, "HTTP/1.1 403 Forbidden\r\n"))
			assert.True(t, strings.HasSuffix(got, "Content-Length: 4\r\n\r\nbody"))
		})
	})
}

func TestCheckErrorText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SafeError を通したエラーを受け入れる", func(t *testing.T) {
			t.Parallel()

			CheckErrorText(t, JSONErrorBody, func(t *testing.T, endpoint string) error {
				t.Helper()
				return awsclient.SafeError(receive(t, endpoint))
			})
		})
	})
}

func Test_errorText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の無いエラーの文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "plain", errorText(t, xerrors.New("plain")))
		})
	})
}

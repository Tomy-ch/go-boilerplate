package awsclient

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/pkg/xerrors"
)

const peerText = "responsemark"

// receiveOnce は、endpoint から 1 回受信し、SDK のエラーをそのまま返します。outbound が nil なら SDK 既定の client を使います。
func receiveOnce(t *testing.T, endpoint string, outbound aws.HTTPClient) error {
	t.Helper()

	cfg, err := Resolve(t.Context(), Config{
		Region: "us-east-1", AccessKeyID: "dummy-key", SecretAccessKey: "dummy-secret", HTTPClient: outbound,
	})
	require.NoError(t, err)
	client := sqs.NewFromConfig(cfg, func(o *sqs.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.Retryer = retry.NewStandard(func(so *retry.StandardOptions) { so.MaxBackoff = time.Millisecond })
	})
	_, err = client.ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{QueueUrl: aws.String(endpoint + "/queue")})
	require.Error(t, err)
	return err
}

func apiError() error {
	return &smithy.GenericAPIError{Code: "AccessDenied", Message: peerText}
}

func TestSafeError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相手の文を残さず、判定は元のエラーのまま", func(t *testing.T) {
			t.Parallel()

			err := receiveOnce(t, awskit.NewServer(t, awskit.ErrorResponse(awskit.JSONErrorBody)).URL,
				otelhttpclient.NewDisabledOutboundHTTPClient(true))

			got := SafeError(err)

			assert.Equal(t, "SQS ReceiveMessage: http status 403, code AccessDenied, request id request-1", got.Error())
			assert.NotContains(t, fmt.Sprintf("%+v", xerrors.Wrap(got, "receive")), peerText)
			var api smithy.APIError
			require.True(t, xerrors.As(got, &api))
			assert.Equal(t, peerText, api.ErrorMessage())
		})

		t.Run("nil は nil のまま返す", func(t *testing.T) {
			t.Parallel()

			assert.NoError(t, SafeError(nil))
		})
	})
}

func TestSafeErrorKeepsRetryAttempts(t *testing.T) {
	t.Parallel()

	attempts := func(t *testing.T, response string, outbound aws.HTTPClient) int {
		t.Helper()

		server := awskit.NewServer(t, response)
		_ = receiveOnce(t, server.URL, outbound)
		return server.Requests()
	}
	compare := func(t *testing.T, response string, want int) {
		t.Helper()

		assert.Equal(t, want, attempts(t, response, nil), "SDK 既定の client")
		assert.Equal(t, want, attempts(t, response, otelhttpclient.NewDisabledOutboundHTTPClient(true)), "文を直す client")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答せずに切られた送信は、SDK 既定の client と同じ回数だけ試す", func(t *testing.T) {
			t.Parallel()
			compare(t, "", retry.DefaultMaxAttempts)
		})

		t.Run("読めない応答は、SDK 既定の client と同じ回数だけ試す", func(t *testing.T) {
			t.Parallel()
			compare(t, awskit.MalformedResponse, retry.DefaultMaxAttempts)
		})

		t.Run("途中で切れた本文は、SDK 既定の client と同じ回数だけ試す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				attempts(t, awskit.TruncatedResponse, nil),
				attempts(t, awskit.TruncatedResponse, otelhttpclient.NewDisabledOutboundHTTPClient(true)),
			)
		})

		t.Run("拒まれた呼び出しは、どちらの client も 1 回で終える", func(t *testing.T) {
			t.Parallel()
			compare(t, awskit.ErrorResponse(awskit.JSONErrorBody), 1)
		})

		t.Run("接続を断られた送信は、どちらの client も上限まで試す", func(t *testing.T) {
			t.Parallel()

			listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			endpoint := "http://" + listener.Addr().String()
			require.NoError(t, listener.Close())

			for _, outbound := range []aws.HTTPClient{nil, otelhttpclient.NewDisabledOutboundHTTPClient(true)} {
				var exhausted *retry.MaxAttemptsError
				require.True(t, xerrors.As(receiveOnce(t, endpoint, outbound), &exhausted))
				assert.Equal(t, retry.DefaultMaxAttempts, exhausted.Attempt)
			}
		})
	})
}

func TestSafeToken(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コードと request ID の形なら、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "AWS.SimpleQueueService.NonExistentQueue", SafeToken("AWS.SimpleQueueService.NonExistentQueue"))
			assert.Equal(t, "0f1e-2d_3c:4b", SafeToken("0f1e-2d_3c:4b"))
			assert.Equal(t, strings.Repeat("a", maxTokenLength), SafeToken(strings.Repeat("a", maxTokenLength)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の値、長すぎる値、ほかの文字を含む値は invalid にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, invalidToken, SafeToken(""))
			assert.Equal(t, invalidToken, SafeToken(strings.Repeat("a", maxTokenLength+1)))
			assert.Equal(t, invalidToken, SafeToken("access denied"))
			assert.Equal(t, invalidToken, SafeToken("a/b"))
			assert.Equal(t, invalidToken, SafeToken("a\nb"))
			assert.Equal(t, invalidToken, SafeToken("拒否"))
		})
	})
}

func Test_operationText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("資格情報の取得の失敗は、内側の操作まで残す", func(t *testing.T) {
			t.Parallel()

			err := &smithy.OperationError{ServiceID: "S3", OperationName: "PutObject", Err: xerrors.Wrap(
				&smithy.OperationError{ServiceID: "STS", OperationName: "AssumeRole", Err: apiError()}, "get identity",
			)}

			assert.Equal(t, "S3 PutObject: credentials: STS AssumeRole: code AccessDenied", operationText(err))
		})

		t.Run("操作の名前が無いエラーは、失敗の項目だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "context canceled", operationText(context.Canceled))
		})
	})
}

func Test_failureText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("段階、試行の回数、原因の順に並べる", func(t *testing.T) {
			t.Parallel()

			err := &retry.MaxAttemptsError{Attempt: 3, Err: &smithyhttp.RequestSendError{Err: context.DeadlineExceeded}}

			assert.Equal(t, "request sending, attempts 3, context deadline exceeded", failureText(err))
		})

		t.Run("API のエラーには、型の名前を足さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "code AccessDenied", failureText(apiError()))
		})
	})
}

func Test_responseDetails(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形の合わないコードは invalid にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"code invalid"}, responseDetails(&smithy.GenericAPIError{Code: peerText + " text"}))
		})

		t.Run("応答から分かる項目が無ければ空", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, responseDetails(xerrors.New(peerText)))
		})
	})
}

func Test_hasStatus(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答の無いエラーは false", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasStatus(&smithyhttp.ResponseError{}))
			assert.False(t, hasStatus(&smithyhttp.ResponseError{Response: &smithyhttp.Response{}}))
		})

		t.Run("SDK が送信の失敗に付ける空の応答は false、受け取った応答は true", func(t *testing.T) {
			t.Parallel()

			outbound := otelhttpclient.NewDisabledOutboundHTTPClient(true)
			var unsent, answered *smithyhttp.ResponseError
			require.True(t, xerrors.As(receiveOnce(t, awskit.NewServer(t, "").URL, outbound), &unsent))
			require.True(t, xerrors.As(
				receiveOnce(t, awskit.NewServer(t, awskit.ErrorResponse(awskit.JSONErrorBody)).URL, outbound), &answered,
			))

			assert.False(t, hasStatus(unsent))
			assert.True(t, hasStatus(answered))
		})
	})
}

func Test_failureStage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包んでいる型から段階を選び、内側の原因を返す", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.New(peerText)
			check := func(want string, err error) {
				stage, got := failureStage(err)
				assert.Equal(t, want, stage)
				assert.Equal(t, cause, got)
			}

			check("request encoding", &smithy.SerializationError{Err: cause})
			check("request signing", &v4.SigningError{Err: cause})
			check("request sending", &smithyhttp.RequestSendError{Err: cause})
			check("response decoding", &smithy.DeserializationError{Err: cause})
			check("", cause)
		})

		t.Run("資格情報を得られなかったエラーは credentials にする", func(t *testing.T) {
			t.Parallel()

			stage, _ := failureStage(xerrors.New(identityPrefix + peerText))

			assert.Equal(t, "credentials", stage)
		})
	})
}

func Test_causeText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("table の作成を待ち切れなかった文は、そのまま返す", func(t *testing.T) {
			t.Parallel()

			got, ok := causeText(xerrors.New(waitExceededText))

			assert.True(t, ok)
			assert.Equal(t, waitExceededText, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種類の分からないエラーは、文を残さない", func(t *testing.T) {
			t.Parallel()

			got, ok := causeText(xerrors.New(peerText))

			assert.False(t, ok)
			assert.NotContains(t, got, peerText)
		})
	})
}

func Test_isAPIError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サービスが返したエラーだけ true", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isAPIError(xerrors.Wrap(apiError(), "call")))
			assert.False(t, isAPIError(context.Canceled))
		})
	})
}

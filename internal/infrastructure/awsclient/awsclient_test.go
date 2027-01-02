package awsclient_test

import (
	"bytes"
	"context"
	"log"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/awsclient"
	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
)

// isolateCredentialChain は、SDK 既定の credential chain が実行マシンの設定を拾わないようにします。
// 共有プロファイル・IMDS・コンテナ資格情報のいずれも見に行かせないことで、chain 側の解決結果を
// テストが完全に決められるようにします。
func isolateCredentialChain(t *testing.T) {
	t.Helper()

	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_ACCESS_KEY", "")
	t.Setenv("AWS_SECRET_KEY", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", t.TempDir()+"/credentials")
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/config")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "")
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN", "")
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "")
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", "")
	t.Setenv("AWS_ROLE_ARN", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
}

//nolint:paralleltest // isolateCredentialChain が t.Setenv を使用するため並列化不可
func TestResolve(t *testing.T) {
	//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
	t.Run("正常系", func(t *testing.T) {
		t.Run("SDK の警告は、値を除いて標準のログへ書く", func(t *testing.T) {
			isolateCredentialChain(t)
			t.Setenv("AWS_PROFILE", "")
			var written bytes.Buffer
			previous := log.Default().Writer()
			log.SetOutput(&written)
			t.Cleanup(func() { log.SetOutput(previous) })
			server := awskit.NewServer(t,
				"HTTP/1.1 200 OK\r\nDate: "+awskit.Mark+"\r\nConnection: close\r\nContent-Length: 2\r\n\r\n{}")
			cfg, err := awsclient.Resolve(t.Context(), awsclient.Config{
				Region: "us-east-1", AccessKeyID: "dummy-key", SecretAccessKey: "dummy-secret",
				HTTPClient: otelhttpclient.NewDisabledOutboundHTTPClient(true),
			})
			require.NoError(t, err)

			_, err = sqs.NewFromConfig(cfg, func(o *sqs.Options) { o.BaseEndpoint = aws.String(server.URL) }).
				ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{QueueUrl: aws.String(server.URL + "/queue")})

			require.NoError(t, err)
			assert.Contains(t, written.String(), "failed to parse response Date header value, got (omitted)")
			assert.NotContains(t, written.String(), awskit.Mark)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("明示注入した静的資格情報で解決する", func(t *testing.T) {
			isolateCredentialChain(t)

			got, err := awsclient.Resolve(t.Context(), awsclient.Config{
				Region:          "ap-northeast-1",
				AccessKeyID:     "dummy-key",
				SecretAccessKey: "dummy-secret",
			})

			require.NoError(t, err)
			assert.Equal(t, "ap-northeast-1", got.Region)
			creds, err := got.Credentials.Retrieve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "dummy-key", creds.AccessKeyID)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("資格情報が空なら SDK 既定の chain へ委ねる", func(t *testing.T) {
			isolateCredentialChain(t)
			// chain の環境変数プロバイダだけを生かす。明示注入が無くても解決できる経路の代表。
			t.Setenv("AWS_ACCESS_KEY_ID", "chain-key")
			t.Setenv("AWS_SECRET_ACCESS_KEY", "chain-secret")

			got, err := awsclient.Resolve(t.Context(), awsclient.Config{Region: "us-east-1"})

			require.NoError(t, err)
			creds, err := got.Credentials.Retrieve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "chain-key", creds.AccessKeyID)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("API 呼び出し用の HTTPClient を割り当てる", func(t *testing.T) {
			isolateCredentialChain(t)
			outbound := otelhttpclient.NewDisabledOutboundHTTPClient(true)

			got, err := awsclient.Resolve(t.Context(), awsclient.Config{
				Region:          "us-east-1",
				AccessKeyID:     "dummy-key",
				SecretAccessKey: "dummy-secret",
				HTTPClient:      outbound,
			})

			require.NoError(t, err)
			assert.Same(t, outbound, got.HTTPClient)
		})
	})

	//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定を読めなければ、理由の中の値を残さずに失敗する", func(t *testing.T) {
			isolateCredentialChain(t)
			t.Setenv("AWS_PROFILE", awskit.Mark)

			_, err := awsclient.Resolve(t.Context(), awsclient.Config{Region: "us-east-1"})

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
			require.ErrorContains(t, err, "load config: ")
			assert.NotContains(t, err.Error(), awskit.Mark)
		})

		t.Run("資格情報の取得先が断れば、説明の文を残さず、状態を残して失敗する", func(t *testing.T) {
			isolateCredentialChain(t)
			body := `{"code":"AccessDenied","message":"` + awskit.Mark + `"}`
			server := awskit.NewServer(t, awskit.ErrorResponse(body))
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", server.URL)

			_, err := awsclient.Resolve(t.Context(), awsclient.Config{Region: "us-east-1"})

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
			require.ErrorContains(t, err, "retrieve credentials: ")
			require.ErrorContains(t, err, "http status 403")
			assert.Equal(t, 1, server.Requests())
			assert.NotContains(t, err.Error(), awskit.Mark)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("アクセスキーだけの指定を弾く", func(t *testing.T) {
			isolateCredentialChain(t)

			_, err := awsclient.Resolve(t.Context(), awsclient.Config{
				Region:      "us-east-1",
				AccessKeyID: "dummy-key",
			})

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("シークレットだけの指定を弾く", func(t *testing.T) {
			isolateCredentialChain(t)

			_, err := awsclient.Resolve(t.Context(), awsclient.Config{
				Region:          "us-east-1",
				SecretAccessKey: "dummy-secret",
			})

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("chain が資格情報を解決できなければ起動時に失敗する", func(t *testing.T) {
			isolateCredentialChain(t)

			_, err := awsclient.Resolve(t.Context(), awsclient.Config{Region: "us-east-1"})

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
		})

		//nolint:paralleltest // 親が t.Setenv を使用するため並列化不可
		t.Run("呼び出し元の締切が切れていれば解決を試みない", func(t *testing.T) {
			isolateCredentialChain(t)
			// 起動時の確認は独自の締切を持つが、呼び出し元の締切から切り離してはならない。
			// 切り離すと、停止処理に入ったプロセスが解決の完了を待ち続ける。
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := awsclient.Resolve(ctx, awsclient.Config{
				Region:          "us-east-1",
				AccessKeyID:     "dummy-key",
				SecretAccessKey: "dummy-secret",
			})

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
			// sentinel でラップする際に原因の identity は落ちるため、打ち切りの理由は文言で確かめる。
			require.ErrorContains(t, err, context.Canceled.Error())
		})
	})
}

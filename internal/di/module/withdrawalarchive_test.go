package module

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/worker/withdrawalarchive"
	"go-boilerplate/internal/infrastructure/awsclient"
	"go-boilerplate/internal/infrastructure/queue/sqs"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	mock_withdrawal "go-boilerplate/internal/usecase/withdrawal/mock"
)

const (
	testConsumerQueueURL    = "http://elasticmq:9324/000000000000/gobp-events"
	testConsumerQueueDLQURL = "http://elasticmq:9324/000000000000/gobp-events-dlq"
)

func newConsumerQueueConfig(t *testing.T, url, region string) *config.ConsumerQueueConfig {
	t.Helper()

	cfg := config.NewConsumerQueueConfig(config.MockConfigForTest(t, func(in *config.Loader) {
		in.ConsumerQueue.URL = url
		in.ConsumerQueue.DLQURL = testConsumerQueueDLQURL
		in.ConsumerQueue.Region = region
		in.ConsumerQueue.AccessKeyID = "dummy-key"
		in.ConsumerQueue.SecretAccessKey = "dummy-secret"
	}))
	return cfg
}

func resolveWithdrawalArchiveQueue(t *testing.T, edit func(in *config.Loader)) (withdrawalArchiveQueue, error) {
	t.Helper()

	cfg := config.MockConfigForTest(t, func(in *config.Loader) {
		in.ConsumerQueue.URL = testConsumerQueueURL
		in.ConsumerQueue.Region = "us-east-1"
		in.ConsumerQueue.AccessKeyID = "dummy-key"
		in.ConsumerQueue.SecretAccessKey = "dummy-secret"
		edit(in)
	})
	return provideWithdrawalArchiveQueue(
		config.NewConsumerQueueConfig(cfg),
		config.NewWorkerConfig(cfg),
		config.NewEndpointConfig(cfg),
		otelhttpclient.NewDisabledOutboundHTTPClient(true),
	)
}

func newWithdrawalArchiveQueueForTest(t *testing.T) withdrawalArchiveQueue {
	t.Helper()

	queue, err := provideWithdrawalArchiveQueue(
		newConsumerQueueConfig(t, testConsumerQueueURL, "us-east-1"),
		config.NewWorkerConfig(config.MockConfigForTest(t)),
		config.NewEndpointConfig(config.MockConfigForTest(t)),
		otelhttpclient.NewDisabledOutboundHTTPClient(true),
	)
	require.NoError(t, err)
	return queue
}

func Test_provideWithdrawalArchiveQueue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("config を adapter 設定へ写す", func(t *testing.T) {
			t.Parallel()

			got, err := provideWithdrawalArchiveQueue(
				newConsumerQueueConfig(t, testConsumerQueueURL, "us-east-1"),
				config.NewWorkerConfig(config.MockConfigForTest(t)),
				config.NewEndpointConfig(config.MockConfigForTest(t)),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)

			require.NoError(t, err)
			assert.NotNil(t, got.api)
			assert.Equal(t, testConsumerQueueURL, got.cfg.QueueURL)
			assert.Equal(t, testConsumerQueueDLQURL, got.cfg.DLQURL)
			// 受信条件は config の既定値がそのまま adapter へ渡ることを固定する。
			cfg := config.NewConsumerQueueConfig(config.MockConfigForTest(t))
			assert.Equal(t, cfg.MaxMessages(), got.cfg.MaxMessages)
			assert.Equal(t, cfg.WaitTimeSeconds(), got.cfg.WaitTimeSeconds)
			assert.Equal(t, cfg.VisibilityTimeout(), got.cfg.VisibilityTimeout)
		})

		t.Run("待機と可視性の 0 はそのまま adapter 設定へ写す", func(t *testing.T) {
			t.Parallel()

			got, err := resolveWithdrawalArchiveQueue(t, func(in *config.Loader) {
				in.ConsumerQueue.WaitTimeSeconds = 0
				in.ConsumerQueue.VisibilityTimeout = 0
			})

			require.NoError(t, err)
			assert.Zero(t, got.cfg.WaitTimeSeconds)
			assert.Zero(t, got.cfg.VisibilityTimeout)
		})

		t.Run("engine の延長の倍率で 12 時間に収まる周期を通す", func(t *testing.T) {
			t.Parallel()

			got, err := resolveWithdrawalArchiveQueue(t, func(in *config.Loader) {
				in.ConsumerQueue.VisibilityTimeout = 43200
				in.Worker.ExtendInterval = 3*time.Hour + time.Second
			})

			require.NoError(t, err)
			assert.NotNil(t, got.api)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キュー URL が空なら起動時点で弾く", func(t *testing.T) {
			t.Parallel()

			got, err := provideWithdrawalArchiveQueue(
				newConsumerQueueConfig(t, "", "us-east-1"),
				config.NewWorkerConfig(config.MockConfigForTest(t)),
				config.NewEndpointConfig(config.MockConfigForTest(t)),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)

			require.ErrorIs(t, err, ErrInvalidConsumerQueue)
			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Nil(t, got.api)
		})

		t.Run("region が空なら起動時点で弾く", func(t *testing.T) {
			t.Parallel()

			got, err := provideWithdrawalArchiveQueue(
				newConsumerQueueConfig(t, testConsumerQueueURL, ""),
				config.NewWorkerConfig(config.MockConfigForTest(t)),
				config.NewEndpointConfig(config.MockConfigForTest(t)),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)

			require.ErrorIs(t, err, ErrInvalidConsumerQueue)
			assert.Nil(t, got.api)
		})

		t.Run("資格情報も不正なら待機の範囲の外を先に返す", func(t *testing.T) {
			t.Parallel()

			got, err := resolveWithdrawalArchiveQueue(t, func(in *config.Loader) {
				in.ConsumerQueue.WaitTimeSeconds = 21
				in.ConsumerQueue.SecretAccessKey = ""
			})

			require.ErrorIs(t, err, sqs.ErrInvalidConfig)
			assert.Nil(t, got.api)
		})

		t.Run("待機が SQS の範囲の外なら起動時点で弾く", func(t *testing.T) {
			t.Parallel()

			got, err := resolveWithdrawalArchiveQueue(t, func(in *config.Loader) {
				in.ConsumerQueue.WaitTimeSeconds = 21
			})

			require.ErrorIs(t, err, ErrInvalidConsumerQueue)
			require.ErrorIs(t, err, sqs.ErrInvalidConfig)
			assert.Nil(t, got.api)
		})

		t.Run("延長の周期が可視性と同じなら起動時点で弾く", func(t *testing.T) {
			t.Parallel()

			got, err := resolveWithdrawalArchiveQueue(t, func(in *config.Loader) {
				in.ConsumerQueue.VisibilityTimeout = 30
				in.Worker.ExtendInterval = 30 * time.Second
			})

			require.ErrorIs(t, err, ErrInvalidConsumerQueue)
			require.ErrorIs(t, err, sqs.ErrInvalidConfig)
			assert.Nil(t, got.api)
		})

		t.Run("engine の延長の倍率で 12 時間を超える周期なら起動時点で弾く", func(t *testing.T) {
			t.Parallel()

			got, err := resolveWithdrawalArchiveQueue(t, func(in *config.Loader) {
				in.ConsumerQueue.VisibilityTimeout = 43200
				in.Worker.ExtendInterval = 5 * time.Hour
			})

			require.ErrorIs(t, err, ErrInvalidConsumerQueue)
			require.ErrorIs(t, err, sqs.ErrInvalidConfig)
			assert.Nil(t, got.api)
		})

		t.Run("資格情報の解決に失敗したら伝播する", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewConsumerQueueConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.ConsumerQueue.URL = testConsumerQueueURL
				in.ConsumerQueue.DLQURL = testConsumerQueueDLQURL
				in.ConsumerQueue.Region = "us-east-1"
				in.ConsumerQueue.AccessKeyID = "dummy-key"
				in.ConsumerQueue.SecretAccessKey = ""
			}))

			got, err := provideWithdrawalArchiveQueue(
				cfg,
				config.NewWorkerConfig(config.MockConfigForTest(t)),
				config.NewEndpointConfig(config.MockConfigForTest(t)),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)

			require.ErrorIs(t, err, awsclient.ErrInvalidCredentials)
			assert.Nil(t, got.api)
		})
	})
}

func Test_provideWithdrawalArchiveWorker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("broker adapter を束ねた退会証跡 worker を返す", func(t *testing.T) {
			t.Parallel()

			got := provideWithdrawalArchiveWorker(
				newWithdrawalArchiveQueueForTest(t),
				mock_withdrawal.NewMockUsecase(gomock.NewController(t)),
				observability.NewNoopTracerFactory(t),
				logging.NewTestLogger(t),
			)

			assert.Equal(t, withdrawalarchive.Name, got.Name())
			assert.NotNil(t, got.Consumer())
			assert.NotNil(t, got.FailureHandler())
		})

		t.Run("DLQ URL が無ければ退避先を配線しない", func(t *testing.T) {
			t.Parallel()
			cfg := config.NewConsumerQueueConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.ConsumerQueue.URL = testConsumerQueueURL
				in.ConsumerQueue.DLQURL = ""
				in.ConsumerQueue.Region = "us-east-1"
				in.ConsumerQueue.AccessKeyID = "dummy-key"
				in.ConsumerQueue.SecretAccessKey = "dummy-secret"
			}))
			queue, err := provideWithdrawalArchiveQueue(
				cfg,
				config.NewWorkerConfig(config.MockConfigForTest(t)),
				config.NewEndpointConfig(config.MockConfigForTest(t)),
				otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)
			require.NoError(t, err)

			got := provideWithdrawalArchiveWorker(
				queue,
				mock_withdrawal.NewMockUsecase(gomock.NewController(t)),
				observability.NewNoopTracerFactory(t),
				logging.NewTestLogger(t),
			)

			assert.Nil(t, got.FailureHandler())
		})
	})
}

func Test_provideWithdrawalArchiveQueueStats(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("worker 名と adapter 種別を持つ収集対象を返す", func(t *testing.T) {
			t.Parallel()

			got := provideWithdrawalArchiveQueueStats(
				newWithdrawalArchiveQueueForTest(t),
				observability.NewNoopTracerFactory(t),
			)

			assert.Equal(t, withdrawalarchive.Name, got.WorkerName)
			assert.Equal(t, withdrawalArchiveAdapter, got.Adapter)
			assert.NotNil(t, got.Provider)
		})
	})
}

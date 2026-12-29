package module

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	workerengine "go-boilerplate/internal/controller/worker"
	"go-boilerplate/internal/controller/worker/withdrawalarchive"
	"go-boilerplate/internal/infrastructure/queue/sqs"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	queuemetrics "go-boilerplate/internal/observability/metrics/queue"
	workerbd "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/internal/usecase/withdrawal"
	"go-boilerplate/pkg/xerrors"

	"go.uber.org/fx"
)

// withdrawalArchiveAdapter は、退会証跡 worker が使う broker adapter の種別です（metric ラベル）。
const withdrawalArchiveAdapter = "sqs"

// ErrInvalidConsumerQueue は、consume 対象キューの設定が不正であることを示すエラーです。
var ErrInvalidConsumerQueue = xerrors.Wrap(apperror.ErrInvalidArgument, "invalid consumer queue")

// withdrawalArchiveQueue は、退会証跡 worker が使う broker クライアントと adapter 設定です。
// worker 本体と滞留量の収集対象が同じ接続を共有するよう、DI グラフ上で 1 度だけ解決します。
type withdrawalArchiveQueue struct {
	api sqs.API
	cfg sqs.Config
}

// withdrawalArchiveRegistration は、退会証跡 worker を [WorkerModule] へ登録するための結線をまとめて返します。
// RealtimeRevocationModule は、退会の usecase が購読の権利を失効させるために要ります。
func withdrawalArchiveRegistration() fx.Option {
	return fx.Options(
		fx.Provide(provideWithdrawalArchiveQueue),
		provideWorkers(provideWithdrawalArchiveWorker),
		provideQueueStatsTargets(provideWithdrawalArchiveQueueStats),
		RealtimeRevocationModule(),
	)
}

// provideWithdrawalArchiveQueue は、config から consume 側の SQS クライアントと adapter 設定を解決します。
// 機能しない設定のまま起動すると、受信できない・再配送が続くといった形でしか現れないため、
// クライアントを作る前に弾き、[ErrInvalidConsumerQueue] を返します。
func provideWithdrawalArchiveQueue(
	cfg config.ConsumerQueueConfig, workerCfg config.WorkerConfig, epCfg config.EndpointConfig,
	outbound *otelhttpclient.OutboundHTTPClient,
) (withdrawalArchiveQueue, error) {
	if cfg.URL() == "" {
		return withdrawalArchiveQueue{}, xerrors.Wrap(ErrInvalidConsumerQueue, "CONSUMER_QUEUE_URL must not be empty")
	}
	if cfg.Region() == "" {
		return withdrawalArchiveQueue{}, xerrors.Wrap(ErrInvalidConsumerQueue, "CONSUMER_QUEUE_REGION must not be empty")
	}

	queueCfg := sqs.Config{
		QueueURL:          cfg.URL(),
		DLQURL:            cfg.DLQURL(),
		MaxMessages:       cfg.MaxMessages(),
		WaitTimeSeconds:   cfg.WaitTimeSeconds(),
		VisibilityTimeout: cfg.VisibilityTimeout(),
	}
	if err := queueCfg.Validate(workerCfg.ExtendInterval(), workerengine.ExtendVisibilityFactor); err != nil {
		return withdrawalArchiveQueue{}, xerrors.Join(xerrors.Wrap(
			ErrInvalidConsumerQueue,
			"check CONSUMER_QUEUE_WAIT_TIME_SECONDS, CONSUMER_QUEUE_VISIBILITY_TIMEOUT and WORKER_EXTEND_INTERVAL",
		), err)
	}

	api, err := sqs.NewClient(context.Background(), sqs.ClientConfig{
		Endpoint:        epCfg.ConsumerQueue(),
		Region:          cfg.Region(),
		AccessKeyID:     cfg.AccessKeyID(),
		SecretAccessKey: cfg.SecretAccessKey(),
		HTTPClient:      outbound,
	})
	if err != nil {
		return withdrawalArchiveQueue{}, err
	}

	return withdrawalArchiveQueue{
		api: api,
		cfg: queueCfg,
	}, nil
}

// provideWithdrawalArchiveWorker は、退会証跡 worker を組み立てます。
func provideWithdrawalArchiveWorker(
	queue withdrawalArchiveQueue,
	wd withdrawal.Usecase,
	tf observability.TracerFactory,
	logger logging.Logger,
) workerbd.Worker {
	// DLQ URL が無いまま退避先を配線すると、Permanent メッセージの退避が必ず失敗する。engine は
	// 退避に失敗したメッセージを Ack しないため、再配送で戻り続ける。退避先を持たない構成では
	// FailureHandler を配線せず、broker 側の redrive policy に委ねる。
	var failure workerbd.FailureHandler
	if queue.cfg.DLQURL != "" {
		failure = sqs.NewDeadLetter(queue.api, queue.cfg.DLQURL, tf)
	}

	return withdrawalarchive.New(
		sqs.NewConsumer(queue.api, queue.cfg, tf),
		failure,
		wd,
		tf,
		logger,
	)
}

// provideWithdrawalArchiveQueueStats は、退会証跡 worker のキュー滞留量の収集対象を組み立てます。
func provideWithdrawalArchiveQueueStats(
	queue withdrawalArchiveQueue, tf observability.TracerFactory,
) queuemetrics.Target {
	return queuemetrics.Target{
		WorkerName: withdrawalarchive.Name,
		Adapter:    withdrawalArchiveAdapter,
		Provider:   sqs.NewQueueStatsProvider(queue.api, queue.cfg, tf),
	}
}

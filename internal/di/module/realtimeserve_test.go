package module

import (
	"context"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	ctrlrealtime "go-boilerplate/internal/controller/realtime"
	mock_ctrlrealtime "go-boilerplate/internal/controller/realtime/mock"
	realtimeaws "go-boilerplate/internal/infrastructure/realtime/aws"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"
	mock_realtime "go-boilerplate/internal/usecase/realtime/mock"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_provideLeaseKeeper(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	assert.NotNil(
		t,
		provideLeaseKeeper(
			mock_rt.NewMockInstanceLeaseStore(ctrl),
			mock_clock.NewMockClock(ctrl),
			observability.NewNoopTracerFactory(t),
		),
	)
}

func Test_provideRealtimeConsumer(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	deps := ctrlrealtime.EngineDeps{
		Sub:         mock_rt.NewMockInstanceSubscription(ctrl),
		Reprovision: mock_ctrlrealtime.NewMockReprovisioner(ctrl),
		Fanout:      mock_ctrlrealtime.NewMockFanoutObserver(ctrl),
		Wakeups:     mock_ctrlrealtime.NewMockWaker(ctrl),
		Revocations: mock_ctrlrealtime.NewMockRevoker(ctrl),
		Reconciler:  mock_ctrlrealtime.NewMockRevocationReconciler(ctrl),
		Sleeper:     mock_clock.NewMockSleeper(ctrl),
		Logging:     logging.NewTestLogger(t),
		Tracer:      observability.NewNoopTracerFactory(t),
		Metrics:     otelmetrics.NewNoopRealtimeMetrics(t),
	}
	requireNoZeroField(t, deps)

	engine := provideRealtimeConsumer(realtimeConsumerIn{
		Sub:         deps.Sub,
		Reprovision: deps.Reprovision,
		Fanout:      deps.Fanout,
		Wakeups:     deps.Wakeups,
		Revocations: deps.Revocations,
		Reconciler:  deps.Reconciler,
		Sleeper:     deps.Sleeper,
		Logging:     deps.Logging,
		Tracer:      deps.Tracer,
		Metrics:     deps.Metrics,
	})

	requireNoZeroField(t, engine)
	assert.Equal(t, ctrlrealtime.NewEngine(deps, ctrlrealtime.Settings{}), engine)
}

func Test_provideRealtimeHeartbeat(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	assert.NotNil(t, provideRealtimeHeartbeat(
		mock_realtime.NewMockLeaseKeeper(
			ctrl,
		),
		"inst-1",
		mock_clock.NewMockSleeper(ctrl),
		logging.NewTestLogger(t),
		observability.NewNoopTracerFactory(t),
		otelmetrics.NewNoopRealtimeMetrics(t),
	))
}

func Test_provideRealtimeStartupProbe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("EventLog の読み取りが通れば到達可能", func(t *testing.T) {
			t.Parallel()

			log := mock_rt.NewMockEventLogStore(gomock.NewController(t))
			log.EXPECT().Latest(gomock.Any(), gomock.Any()).Return(rt.DeliveryEvent{}, false, nil)

			p := provideRealtimeStartupProbe(provideRealtimeHealth(log))
			assert.Equal(t, realtimeParticipantName, p.Name)
			require.NoError(t, p.Probe(t.Context()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("store に届かなければその失敗を返す", func(t *testing.T) {
			t.Parallel()

			log := mock_rt.NewMockEventLogStore(gomock.NewController(t))
			log.EXPECT().
				Latest(gomock.Any(), gomock.Any()).
				Return(rt.DeliveryEvent{}, false, apperror.ErrUnavailable)

			probe := provideRealtimeStartupProbe(provideRealtimeHealth(log))

			require.ErrorIs(t, probe.Probe(t.Context()), apperror.ErrUnavailable)
		})
	})
}

func Test_provideRealtimeProvisioner(t *testing.T) {
	t.Parallel()

	errBoom := xerrors.New("boom")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動は lease → 受信先、片付けは 受信先 → lease の順", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			gomock.InOrder(
				keeper.EXPECT().Beat(gomock.Any(), rt.InstanceID("inst-1")).Return(nil),
				sub.EXPECT().Provision(gomock.Any(), rt.InstanceID("inst-1")).Return(nil),
				sub.EXPECT().Teardown(gomock.Any()).Return(nil),
				keeper.EXPECT().Release(gomock.Any(), rt.InstanceID("inst-1")).Return(nil),
			)

			p := provideRealtimeProvisioner(sub, keeper, "inst-1")
			assert.Equal(t, realtimeParticipantName, p.Name)
			require.NoError(t, p.Provision(t.Context()))
			require.NoError(t, p.Teardown(t.Context()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("lease が書けなければ受信先を作らない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).Return(errBoom)

			require.ErrorIs(t, provideRealtimeProvisioner(sub, keeper, "inst-1").Provision(t.Context()), errBoom)
		})

		t.Run("受信先を作れなければ、片付けてから lease を取り消して失敗する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			gomock.InOrder(
				keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).Return(nil),
				sub.EXPECT().Provision(gomock.Any(), gomock.Any()).Return(errBoom),
				sub.EXPECT().Teardown(gomock.Any()).Return(nil),
				keeper.EXPECT().Release(gomock.Any(), gomock.Any()).Return(nil),
			)

			require.ErrorIs(t, provideRealtimeProvisioner(sub, keeper, "inst-1").Provision(t.Context()), errBoom)
		})

		t.Run("受信先を作れず片付けにも失敗したら lease は残す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			gomock.InOrder(
				keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).Return(nil),
				sub.EXPECT().Provision(gomock.Any(), gomock.Any()).Return(errBoom),
				sub.EXPECT().Teardown(gomock.Any()).Return(apperror.ErrUnavailable),
			)

			err := provideRealtimeProvisioner(sub, keeper, "inst-1").Provision(t.Context())
			require.ErrorIs(t, err, errBoom)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("片付けに失敗したら lease は残す（orphan cleanup が辿れるようにする）", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			sub.EXPECT().Teardown(gomock.Any()).Return(errBoom)

			require.ErrorIs(t, provideRealtimeProvisioner(sub, keeper, "inst-1").Teardown(t.Context()), errBoom)
		})

		t.Run("片付けの後に lease の取り消しが失敗すればその失敗を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			sub.EXPECT().Teardown(gomock.Any()).Return(nil)
			keeper.EXPECT().Release(gomock.Any(), gomock.Any()).Return(apperror.ErrUnavailable)

			require.ErrorIs(t, provideRealtimeProvisioner(sub, keeper, "inst-1").Teardown(t.Context()), apperror.ErrUnavailable)
		})
	})
}

func Test_provideRealtimeConsumerRunner(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	sub := mock_rt.NewMockInstanceSubscription(ctrl)
	ran := make(chan struct{})
	var once sync.Once
	sub.EXPECT().
		Receive(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ int) ([]rt.Notification, error) {
			once.Do(func() { close(ran) })
			<-ctx.Done()

			return nil, ctx.Err()
		}).
		MinTimes(1)
	fanout := mock_ctrlrealtime.NewMockFanoutObserver(ctrl)
	// runner は engine を実際に回すので、受信のたびに観測が届きます（値の検証は engine 側のテスト）。
	fanout.EXPECT().ObserveFanout(gomock.Any()).AnyTimes()

	engine := provideRealtimeConsumer(realtimeConsumerIn{
		Sub:         sub,
		Reprovision: mock_ctrlrealtime.NewMockReprovisioner(ctrl),
		Fanout:      fanout,
		Wakeups:     mock_ctrlrealtime.NewMockWaker(ctrl),
		Revocations: mock_ctrlrealtime.NewMockRevoker(ctrl),
		Reconciler:  mock_ctrlrealtime.NewMockRevocationReconciler(ctrl),
		Sleeper:     mock_clock.NewMockSleeper(ctrl),
		Logging:     logging.NewTestLogger(t),
		Tracer:      observability.NewNoopTracerFactory(t),
		Metrics:     otelmetrics.NewNoopRealtimeMetrics(t),
	})

	r := provideRealtimeConsumerRunner(engine)
	assert.Equal(t, "realtime-consumer", r.Name)

	start, stop := r.Runner.Bind()
	require.NoError(t, start(t.Context()))
	<-ran // Body が engine を回している
	require.NoError(t, stop(t.Context()))
}

func Test_provideRealtimeHeartbeatRunner(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
	ran := make(chan struct{})
	var once sync.Once
	keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, rt.InstanceID) error {
		once.Do(func() { close(ran) })

		return nil
	}).MinTimes(1)
	sleeper := mock_clock.NewMockSleeper(ctrl)
	sleeper.EXPECT().Sleep(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ time.Duration) error {
		<-ctx.Done()

		return ctx.Err()
	}).AnyTimes()
	heartbeat := provideRealtimeHeartbeat(
		keeper,
		"inst-1",
		sleeper,
		logging.NewTestLogger(t),
		observability.NewNoopTracerFactory(t),
		otelmetrics.NewNoopRealtimeMetrics(t),
	)

	r := provideRealtimeHeartbeatRunner(heartbeat)
	assert.Equal(t, "realtime-heartbeat", r.Name)

	start, stop := r.Runner.Bind()
	require.NoError(t, start(t.Context()))
	<-ran // Body が heartbeat を回している
	require.NoError(t, stop(t.Context()))
}

func Test_provideRealtimeReprovisioner(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("lease を書き直してから受信先を作り直す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)

			// この順序が逆になると、lease に指されない queue ができて orphan cleanup から辿れなくなる。
			gomock.InOrder(
				keeper.EXPECT().Beat(gomock.Any(), rt.InstanceID("inst-1")).Return(nil),
				sub.EXPECT().Provision(gomock.Any(), rt.InstanceID("inst-1")).Return(nil),
			)

			require.NoError(t, provideRealtimeReprovisioner(sub, keeper, "inst-1").Reprovision(t.Context()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("lease を書き直せなければ受信先を作らない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			sub := mock_rt.NewMockInstanceSubscription(ctrl)
			keeper := mock_realtime.NewMockLeaseKeeper(ctrl)
			keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).Return(apperror.ErrUnavailable)

			err := provideRealtimeReprovisioner(sub, keeper, "inst-1").Reprovision(t.Context())
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("lease を書き直す間に停止が始まったら、受信先を作るための接続を始めない", func(t *testing.T) {
			t.Parallel()

			var dials atomic.Int32
			dialed := func() {}
			clients, err := realtimeaws.NewClients(t.Context(), realtimeaws.ClientConfig{
				Endpoint: "http://aws.test", Region: "us-east-1", AccessKeyID: "k", SecretAccessKey: "s",
				HTTPClient: &http.Client{Transport: &http.Transport{
					DialContext: func(context.Context, string, string) (net.Conn, error) {
						dials.Add(1)
						dialed()

						return nil, xerrors.New("dial refused")
					},
				}},
			})
			require.NoError(t, err)

			keeper := mock_realtime.NewMockLeaseKeeper(gomock.NewController(t))
			reprovision := func(ctx context.Context) error {
				sub := realtimeaws.NewInstanceSubscription(
					clients.SNS, clients.SQS,
					realtimeaws.SubscriptionTarget{TopicARN: "arn:aws:sns:us-east-1:000000000000:topic", QueuePrefix: "realtime-test"},
					realtimeaws.NewQueueAttributes(realtimeaws.QueueAttributesInput{}), observability.NewNoopTracerFactory(t),
				)

				return provideRealtimeReprovisioner(sub, keeper, "inst-1").Reprovision(ctx)
			}

			// 停止が始まっていなければ接続を始める。SDK の再試行を待たないよう、接続の中で取り消す。
			running, stopRunning := context.WithCancel(t.Context())
			defer stopRunning()
			dialed = stopRunning
			keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).Return(nil)
			require.ErrorIs(t, reprovision(running), apperror.ErrCanceled)
			require.Equal(t, int32(1), dials.Load())

			stopping, stop := context.WithCancel(t.Context())
			defer stop()
			keeper.EXPECT().Beat(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, rt.InstanceID) error {
				stop()

				return nil
			})
			require.ErrorIs(t, reprovision(stopping), apperror.ErrCanceled)
			assert.Equal(t, int32(1), dials.Load())
		})
	})
}

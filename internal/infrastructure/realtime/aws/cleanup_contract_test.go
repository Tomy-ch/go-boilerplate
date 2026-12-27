package aws_test

import (
	"context"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/infrastructure/dynamodbclient"
	dynamotestkit "go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	"go-boilerplate/internal/infrastructure/instancelease"
	instanceleasedynamo "go-boilerplate/internal/infrastructure/instancelease/dynamodb"
	"go-boilerplate/internal/infrastructure/realtime/aws"
	mock_aws "go-boilerplate/internal/infrastructure/realtime/aws/mock"
	"go-boilerplate/internal/infrastructure/realtime/local"
	"go-boilerplate/internal/infrastructure/realtime/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/clock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/xerrors"
)

var (
	errResponseLost  = xerrors.New("response lost")
	errDeleteRefused = xerrors.New("delete refused")
	errUnsubRefused  = xerrors.New("unsubscribe refused")
)

// cleanupFixture は、実 GoAWS に 1 instance ぶんの受信先を作り、実 DynamoDB Local に lease を置いた状態です。
type cleanupFixture struct {
	clients  aws.Clients
	topicARN string
	prefix   string
	leases   rt.InstanceLeaseStore
	// crashedAt は、instance が最後に生存を報告した時刻です。
	crashedAt time.Time
	// sweepAt は、掃除を行う時刻です。crashedAt から expiry + margin を十分に過ぎています。
	sweepAt time.Time
}

// lostResponseSQS は、queue を作った後に、作成の応答だけを失わせます。
type lostResponseSQS struct {
	aws.SQSAPI
}

// lostResponseSNS は、購読を登録した後に、登録の応答だけを失わせます。
type lostResponseSNS struct {
	aws.SNSAPI
}

func newCleanupFixture(t *testing.T) *cleanupFixture {
	t.Helper()

	dynamo := dynamotestkit.NewTestClient(t)
	table := dynamotestkit.TableName(t, "cleanup_instance_lease")
	require.NoError(t, dynamodbclient.EnsureTable(t.Context(), dynamo, instanceleasedynamo.TableSpec(table)))
	dynamotestkit.DeleteOnCleanup(t, dynamo, table)

	clients := testkit.NewTestClients(t)
	crashedAt := time.Date(2026, time.August, 30, 5, 0, 0, 0, time.UTC)

	return &cleanupFixture{
		clients:   clients,
		topicARN:  testkit.CreateTopic(t, clients, testkit.Name(t, "cleanup")),
		prefix:    testkit.Name(t, "orphan"),
		leases:    instancelease.New(dynamo, table, observability.NewNoopTracerFactory(t)),
		crashedAt: crashedAt,
		// expiry + margin を過ぎた時点。実時間の経過を待たずに回収可能な状態を作る。
		sweepAt: crashedAt.Add(ucrealtime.LeaseExpiry + ucrealtime.LeaseCleanupMargin + time.Minute),
	}
}

// crash は、id の instance が受信先を作ったまま graceful shutdown を経ずに落ちた状態を作ります。
// 停止時の片付けを呼ばないので、受信先と lease の両方が残ります。
func (f *cleanupFixture) crash(t *testing.T, id rt.InstanceID) {
	t.Helper()

	sub := aws.NewInstanceSubscription(
		f.clients.SNS, f.clients.SQS, aws.SubscriptionTarget{TopicARN: f.topicARN, QueuePrefix: f.prefix},
		local.NewQueueAttributes(), observability.NewNoopTracerFactory(t),
	)
	require.NoError(t, sub.Provision(t.Context(), id))

	require.NoError(t, f.leases.Heartbeat(t.Context(), rt.InstanceLease{
		InstanceID:  id,
		HeartbeatAt: f.crashedAt,
		ExpiresAt:   f.crashedAt.Add(ucrealtime.LeaseExpiry),
	}))
}

func (l lostResponseSQS) CreateQueue(
	ctx context.Context, in *sqs.CreateQueueInput, opts ...func(*sqs.Options),
) (*sqs.CreateQueueOutput, error) {
	if _, err := l.SQSAPI.CreateQueue(ctx, in, opts...); err != nil {
		return nil, err
	}

	return nil, errResponseLost
}

func (l lostResponseSNS) Subscribe(
	ctx context.Context, in *sns.SubscribeInput, opts ...func(*sns.Options),
) (*sns.SubscribeOutput, error) {
	if _, err := l.SNSAPI.Subscribe(ctx, in, opts...); err != nil {
		return nil, err
	}

	return nil, errResponseLost
}

// failStart は、id の instance が、作成の応答を失って起動に失敗した状態を作ります。
func (f *cleanupFixture) failStart(t *testing.T, id rt.InstanceID, snsAPI aws.SNSAPI, sqsAPI aws.SQSAPI) {
	t.Helper()

	sub := aws.NewInstanceSubscription(
		snsAPI, sqsAPI, aws.SubscriptionTarget{TopicARN: f.topicARN, QueuePrefix: f.prefix},
		local.NewQueueAttributes(), observability.NewNoopTracerFactory(t),
	)
	require.NoError(t, f.leases.Heartbeat(t.Context(), rt.InstanceLease{
		InstanceID:  id,
		HeartbeatAt: f.crashedAt,
		ExpiresAt:   f.crashedAt.Add(ucrealtime.LeaseExpiry),
	}))
	require.ErrorIs(t, sub.Provision(t.Context(), id), errResponseLost)
	require.Error(t, sub.Teardown(t.Context()), "失敗を返さないと、呼び出し側が lease を消す")
	require.True(t, f.leaseExists(t, id))
}

// sweeper は、owner の名前で掃除する OrphanSweeper を返します。
func (f *cleanupFixture) sweeper(t *testing.T, owner string) ucrealtime.OrphanSweeper {
	t.Helper()

	return f.sweeperOn(t, owner, f.clients.SNS, f.clients.SQS)
}

func (f *cleanupFixture) sweeperOn(
	t *testing.T, owner string, snsAPI aws.SNSAPI, sqsAPI aws.SQSAPI,
) ucrealtime.OrphanSweeper {
	t.Helper()

	tf := observability.NewNoopTracerFactory(t)

	return ucrealtime.NewOrphanSweeper(
		f.leases,
		aws.NewOrphanReclaimer(
			snsAPI, sqsAPI,
			aws.SubscriptionTarget{TopicARN: f.topicARN, QueuePrefix: f.prefix}, tf,
		),
		owner,
		fixedClock(t, f.sweepAt),
		tf,
	)
}

// fixedClock は、掃除の基準時刻を固定した Clock を返します。実時間で expiry + margin を待たずに
// 回収可能な状態を作るために使います。
func fixedClock(t *testing.T, now time.Time) clock.Clock {
	t.Helper()

	clk := mock_clock.NewMockClock(gomock.NewController(t))
	clk.EXPECT().Now().Return(now).AnyTimes()

	return clk
}

// sweeperReclaimer は、fixture の topic と prefix に対する回収の手を返します。
func (f *cleanupFixture) sweeperReclaimer(t *testing.T) rt.OrphanReclaimer {
	t.Helper()

	return aws.NewOrphanReclaimer(
		f.clients.SNS, f.clients.SQS,
		aws.SubscriptionTarget{TopicARN: f.topicARN, QueuePrefix: f.prefix}, observability.NewNoopTracerFactory(t),
	)
}

// queueExists は、id の instance の受信先が実在するかを substrate へ問い合わせます。
func (f *cleanupFixture) queueExists(t *testing.T, id rt.InstanceID) bool {
	t.Helper()

	name, err := aws.QueueName(f.prefix, id)
	require.NoError(t, err)

	_, err = f.clients.SQS.GetQueueUrl(t.Context(), &sqs.GetQueueUrlInput{QueueName: awssdk.String(name)})
	if err == nil {
		return true
	}

	// 判定は production の queueGone と揃える。型付きのエラーだけを見ると、旧来のエラーコードで
	// 「無い」を返す substrate（GoAWS）で、消えたことを確かめられない。
	var gone *sqstypes.QueueDoesNotExist
	if xerrors.As(err, &gone) {
		return false
	}

	var api smithy.APIError
	require.True(t, xerrors.As(err, &api) && api.ErrorCode() == "AWS.SimpleQueueService.NonExistentQueue",
		"queue の存在確認が想定外の失敗をしました: %v", err)

	return false
}

// subscriptionCount は、topic に残っている subscription のうち id の受信先を指すものの数です。
func (f *cleanupFixture) subscriptionCount(t *testing.T, id rt.InstanceID) int {
	t.Helper()

	name, err := aws.QueueName(f.prefix, id)
	require.NoError(t, err)

	out, err := f.clients.SNS.ListSubscriptionsByTopic(t.Context(), &sns.ListSubscriptionsByTopicInput{
		TopicArn: awssdk.String(f.topicARN),
	})
	require.NoError(t, err)

	count := 0
	for _, s := range out.Subscriptions {
		if strings.HasSuffix(awssdk.ToString(s.Endpoint), ":"+name) {
			count++
		}
	}

	return count
}

// leaseExists は、id の lease が残っているかを返します。
func (f *cleanupFixture) leaseExists(t *testing.T, id rt.InstanceID) bool {
	t.Helper()

	// 掃除時刻より後を基準にすれば、期限切れの lease は必ず列挙に現れる。
	leases, err := f.leases.ListExpired(t.Context(), f.sweepAt.Add(time.Hour))
	require.NoError(t, err)

	for _, l := range leases {
		if l.InstanceID == id {
			return true
		}
	}

	return false
}

func TestOrphanCleanupContract(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("crash した instance の subscription・queue・lease を回収する", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.crash(t, "i-crashed")
			require.True(t, f.queueExists(t, "i-crashed"))
			require.Equal(t, 1, f.subscriptionCount(t, "i-crashed"))

			got, err := f.sweeper(t, "job-a").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{Detected: 1, Claimed: 1, Reclaimed: 1}, got)

			assert.False(t, f.queueExists(t, "i-crashed"))
			assert.Equal(t, 0, f.subscriptionCount(t, "i-crashed"))
			assert.False(t, f.leaseExists(t, "i-crashed"))
		})

		t.Run("queue 作成の応答を失った instance の queue を、残った lease から回収する", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.failStart(t, "i-lost-queue", f.clients.SNS, lostResponseSQS{SQSAPI: f.clients.SQS})
			require.True(t, f.queueExists(t, "i-lost-queue"))

			got, err := f.sweeper(t, "job-a").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{Detected: 1, Claimed: 1, Reclaimed: 1}, got)

			assert.False(t, f.queueExists(t, "i-lost-queue"))
			assert.False(t, f.leaseExists(t, "i-lost-queue"))
		})

		t.Run("購読の応答を失った instance の購読を、残った lease から回収する", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.failStart(t, "i-lost-subscription", lostResponseSNS{SNSAPI: f.clients.SNS}, f.clients.SQS)
			require.False(t, f.queueExists(t, "i-lost-subscription"))
			require.Equal(t, 1, f.subscriptionCount(t, "i-lost-subscription"))

			got, err := f.sweeper(t, "job-a").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{Detected: 1, Claimed: 1, Reclaimed: 1}, got)

			assert.Equal(t, 0, f.subscriptionCount(t, "i-lost-subscription"))
			assert.False(t, f.leaseExists(t, "i-lost-subscription"))
		})

		t.Run("prefix を変えた後に queue の削除が一度失敗しても、次の回収が見つけ直して片付ける", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.crash(t, "i-old-prefix")

			renamed := *f
			renamed.prefix = testkit.Name(t, "renamed")

			undeletable := mock_aws.NewMockSQSAPI(gomock.NewController(t))
			undeletable.EXPECT().GetQueueUrl(gomock.Any(), gomock.Any()).DoAndReturn(f.clients.SQS.GetQueueUrl).AnyTimes()
			undeletable.EXPECT().DeleteQueue(gomock.Any(), gomock.Any()).Return(nil, errDeleteRefused)

			_, err := renamed.sweeperOn(t, "job-a", f.clients.SNS, undeletable).Sweep(t.Context())
			require.ErrorIs(t, err, errDeleteRefused)
			require.True(t, f.queueExists(t, "i-old-prefix"))
			require.Equal(t, 1, f.subscriptionCount(t, "i-old-prefix"))
			require.True(t, f.leaseExists(t, "i-old-prefix"))

			renamed.sweepAt = f.sweepAt.Add(ucrealtime.LeaseCleanupOwnershipTTL + time.Minute)

			got, err := renamed.sweeper(t, "job-b").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{Detected: 1, Claimed: 1, Reclaimed: 1}, got)

			assert.False(t, f.queueExists(t, "i-old-prefix"))
			assert.Equal(t, 0, f.subscriptionCount(t, "i-old-prefix"))
			assert.False(t, f.leaseExists(t, "i-old-prefix"))
		})

		t.Run("queue を削除した後に登録の解除が一度失敗しても、次の回収が登録と lease を片付ける", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.crash(t, "i-unsub-failed")

			unremovable := mock_aws.NewMockSNSAPI(gomock.NewController(t))
			unremovable.EXPECT().ListSubscriptionsByTopic(gomock.Any(), gomock.Any()).
				DoAndReturn(f.clients.SNS.ListSubscriptionsByTopic).AnyTimes()
			unremovable.EXPECT().Unsubscribe(gomock.Any(), gomock.Any()).DoAndReturn(
				func(context.Context, *sns.UnsubscribeInput, ...func(*sns.Options)) (*sns.UnsubscribeOutput, error) {
					assert.False(t, f.queueExists(t, "i-unsub-failed"))

					return nil, errUnsubRefused
				},
			)

			_, err := f.sweeperOn(t, "job-a", unremovable, f.clients.SQS).Sweep(t.Context())
			require.ErrorIs(t, err, errUnsubRefused)
			require.False(t, f.queueExists(t, "i-unsub-failed"))
			require.Equal(t, 1, f.subscriptionCount(t, "i-unsub-failed"))
			require.True(t, f.leaseExists(t, "i-unsub-failed"))

			f.sweepAt = f.sweepAt.Add(ucrealtime.LeaseCleanupOwnershipTTL + time.Minute)

			got, err := f.sweeper(t, "job-b").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{Detected: 1, Claimed: 1, Reclaimed: 1}, got)

			assert.Equal(t, 0, f.subscriptionCount(t, "i-unsub-failed"))
			assert.False(t, f.leaseExists(t, "i-unsub-failed"))
		})

		t.Run("2 つの掃除役が同時に走っても 1 つしか引き受けない", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.crash(t, "i-contended")

			// 先行の掃除役が「引き受けたが、まだ回収を終えていない」状態を実 substrate 上に作る。
			// Sweep を完走させると lease まで消えてしまい、後続は列挙が空になるだけで、
			// 引き受けの条件式による相互排除を一度も通らない。
			cutoff := f.sweepAt.Add(-ucrealtime.LeaseCleanupMargin)
			claimed, err := f.leases.AcquireCleanup(t.Context(), rt.CleanupClaim{
				InstanceID:    "i-contended",
				Owner:         "job-a",
				ExpiredBefore: cutoff,
				Now:           f.sweepAt,
				OwnerUntil:    f.sweepAt.Add(ucrealtime.LeaseCleanupOwnershipTTL),
			})
			require.NoError(t, err)
			require.True(t, claimed)

			// 後続は同じ lease を見つけるが、引き受けられないので受信先に触らず見送る。
			got, err := f.sweeper(t, "job-b").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{Detected: 1, Skipped: 1}, got)
			assert.True(t, f.queueExists(t, "i-contended"))
			assert.True(t, f.leaseExists(t, "i-contended"))
		})

		t.Run("繰り返し実行しても同じ状態に収束する", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.crash(t, "i-idempotent")

			_, err := f.sweeper(t, "job-a").Sweep(t.Context())
			require.NoError(t, err)

			again, err := f.sweeper(t, "job-a").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{}, again)
		})

		t.Run("期限切れが安全余裕の内側の instance には触らない", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			f.crash(t, "i-recent")
			// 期限は切れているが安全余裕を過ぎていない時刻で掃除する。
			f.sweepAt = f.crashedAt.Add(ucrealtime.LeaseExpiry + time.Minute)

			got, err := f.sweeper(t, "job-a").Sweep(t.Context())
			require.NoError(t, err)
			assert.Equal(t, ucrealtime.SweepResult{}, got)

			assert.True(t, f.queueExists(t, "i-recent"))
			assert.True(t, f.leaseExists(t, "i-recent"))
		})
	})
}

// TestReceivingEndGoneContract は、外から受信先を消された instance の Receive / Delete が
// ErrReceivingEndGone を返すことを実 substrate に対して確かめる。
//
// この写像はモックでは検証できない。テストが `&sqstypes.QueueDoesNotExist{}` を注入する限り、
// emulator が別のエラー形を返しても全緑のままで、受信ループは消えた受信先に対して永久に空振りする。
// 復旧経路（作り直し）はこの分類を入口にしているので、入口が実基盤で成立することをここで締める。
func TestReceivingEndGoneContract(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信先を外から消されたら ErrReceivingEndGone を返す", func(t *testing.T) {
			t.Parallel()

			f := newCleanupFixture(t)
			sub := aws.NewInstanceSubscription(
				f.clients.SNS, f.clients.SQS, aws.SubscriptionTarget{TopicARN: f.topicARN, QueuePrefix: f.prefix},
				local.NewQueueAttributes(), observability.NewNoopTracerFactory(t),
			)
			require.NoError(t, sub.Provision(t.Context(), "i-gone"))

			// 生きているうちは通常どおり受け取れる（空でも成功）。
			_, err := sub.Receive(t.Context(), 1)
			require.NoError(t, err)

			// orphan cleanup が誤って回収した状態を、実 substrate 上で作る。
			require.NoError(t, f.sweeperReclaimer(t).Reclaim(t.Context(), "i-gone"))

			_, err = sub.Receive(t.Context(), 1)
			require.ErrorIs(t, err, rt.ErrReceivingEndGone)

			err = sub.Delete(t.Context(), rt.Notification{Receipt: "r"})
			require.ErrorIs(t, err, rt.ErrReceivingEndGone)
		})
	})
}

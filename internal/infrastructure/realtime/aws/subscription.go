package aws

import (
	"context"
	"regexp"
	"sync"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

const (
	// maxReceiveBatch は、ReceiveMessage の最大取得件数（SQS の仕様上限）です。
	maxReceiveBatch = 10
	// maxQueueNameLen は、SQS の queue 名の上限です。
	maxQueueNameLen = 80
	// subscriptionProtocol は、SNS から SQS へ届ける subscription の protocol です。
	subscriptionProtocol = "sqs"
	// attrRawMessageDelivery は、SNS envelope を剥がして本文だけを届けさせる subscription 属性です。
	attrRawMessageDelivery = "RawMessageDelivery"
)

// nonExistentSubscriptionCode は、GoAWS が無い subscription の解除に返すエラーコードです。SDK はこれを型付きの
// NotFoundException へ写像しません。
const nonExistentSubscriptionCode = "AWS.SimpleNotificationService.NonExistentSubscription"

// ErrInvalidQueueName は、prefix と instance の識別子から作った queue 名が SQS の制約を満たさないことを示すエラーです。
var ErrInvalidQueueName = xerrors.Wrap(apperror.ErrInvalidArgument, "realtime: invalid instance queue name")

// errLeftoverUnconfirmed は、作成の結果が分からないまま終わり、受信先が残っている可能性があることを示すエラーです。
var errLeftoverUnconfirmed = xerrors.Wrap(apperror.ErrUnavailable, "realtime: creation outcome unknown, resources may remain")

// queueNameRe は、SQS の queue 名に使える文字です（standard queue）。
var queueNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

var _ rt.InstanceSubscription = (*subscription)(nil)

// SubscriptionTarget は、instance の受信先をどの topic に、どの名前で作るかです。
type SubscriptionTarget struct {
	// TopicARN は、subscribe する topic です。
	TopicARN string
	// QueuePrefix は、instance queue 名の先頭です（名前は <QueuePrefix>-<instance id>）。
	QueuePrefix string
}

// subscription は、rt.InstanceSubscription の SNS / SQS 実装です。1 つの instance が 1 組の queue と
// subscription を持ち、その生存期間に閉じます。
type subscription struct {
	sns    SNSAPI
	sqs    SQSAPI
	target SubscriptionTarget
	attrs  AttributesBuilder
	tracer observability.LayerTracer

	mu              sync.Mutex
	instanceID      rt.InstanceID
	queueURL        string
	queueARN        string
	subscriptionARN string
	// ready は、Provision が最後まで成功し、受信に使える状態かを示します。識別子が残っていても false のことがあります。
	ready bool
	// unconfirmed は、作成を試みて識別子を得られず、その後まだ Provision が成功していないことを示します。
	// 作成済みで応答だけを失った場合、識別子が無いので Teardown では消せません。
	unconfirmed bool
}

// NewInstanceSubscription は、target の topic に対する instance 固有の受信先を管理する InstanceSubscription を返します。
func NewInstanceSubscription(
	snsAPI SNSAPI, sqsAPI SQSAPI, target SubscriptionTarget, attrs AttributesBuilder, tf observability.TracerFactory,
) rt.InstanceSubscription {
	return &subscription{sns: snsAPI, sqs: sqsAPI, target: target, attrs: attrs, tracer: tf.Infra()}
}

// QueueName は、prefix と instance の識別子から instance queue の名前を返します。SQS の制約（使える文字と長さ）を
// 満たさないか、識別子が空なら ErrInvalidQueueName を返します。
func QueueName(prefix string, id rt.InstanceID) (string, error) {
	name := prefix + "-" + string(id)
	if id == "" || len(name) > maxQueueNameLen || !queueNameRe.MatchString(name) {
		return "", xerrors.Wrap(ErrInvalidQueueName, name)
	}

	return name, nil
}

// Provision は、queue を作り、属性を設定し、topic へ subscribe して RawMessageDelivery を有効にします。
// 途中で失敗したら、識別子の分かる受信先の片付けを試みてから返します。
func (s *subscription) Provision(ctx context.Context, id rt.InstanceID) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.instanceID != "" && s.instanceID != id {
		return xerrors.Wrap(apperror.ErrConflict, "realtime: already provisioned for another instance")
	}

	if s.ready {
		return nil
	}

	name, err := QueueName(s.target.QueuePrefix, id)
	if err != nil {
		return err
	}

	s.instanceID = id

	if err := s.unsubscribe(ctx); err != nil {
		return err
	}

	if err := s.provision(ctx, name); err != nil {
		// 片付けの失敗も返す。握り潰すと「resource は残っていない」と「消せなかった」を呼び出し側が区別できない。
		return xerrors.Join(err, s.teardown(ctx))
	}

	s.ready, s.unconfirmed = true, false

	return nil
}

// Receive は、long polling で最大 limit 件（0 以下と 10 超は SQS の上限 10 件）を受け取り、Notification へ復元して返します。
func (s *subscription) Receive(ctx context.Context, limit int) ([]rt.Notification, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	queueURL, err := s.currentQueueURL()
	if err != nil {
		return nil, err
	}

	if limit <= 0 || limit > maxReceiveBatch {
		limit = maxReceiveBatch
	}

	out, err := s.sqs.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:              awssdk.String(queueURL),
		MaxNumberOfMessages:   int32(limit),
		WaitTimeSeconds:       receiveWaitSeconds,
		MessageAttributeNames: []string{"All"},
	})
	if err != nil {
		return nil, s.classifyReceivingEnd(err, "receive notifications")
	}

	notifications := make([]rt.Notification, 0, len(out.Messages))
	for _, m := range out.Messages {
		notifications = append(notifications, decodeNotification(m))
	}

	return notifications, nil
}

// Delete は、処理済みの通知を queue から取り除きます。
func (s *subscription) Delete(ctx context.Context, n rt.Notification) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	queueURL, err := s.currentQueueURL()
	if err != nil {
		return err
	}

	if _, err := s.sqs.DeleteMessage(ctx, &sqs.DeleteMessageInput{
		QueueUrl: awssdk.String(queueURL), ReceiptHandle: awssdk.String(n.Receipt),
	}); err != nil {
		return s.classifyReceivingEnd(err, "delete notification")
	}

	return nil
}

// Teardown は、unsubscribe → queue 削除の順に片付けます。片方が失敗しても残りを試み、失敗をまとめて返します。
// 作成の結果が分からないままなら、識別子の分かるものを片付けたうえで失敗を返します。
func (s *subscription) Teardown(ctx context.Context) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	s.mu.Lock()
	defer s.mu.Unlock()

	err := s.teardown(ctx)
	if s.unconfirmed {
		return xerrors.Join(err, errLeftoverUnconfirmed)
	}

	return err
}

// classifyReceivingEnd は、受信の失敗を分類します。受信先がもう無いなら、キャッシュした識別子を捨てて
// ErrReceivingEndGone を返します。作り直しはここでは行いません — 順序を持つ呼び出し側の役割です
// （package README の Port mapping / docs/design/realtime-delivery.md §2.5）。
func (s *subscription) classifyReceivingEnd(cause error, op string) error {
	if !queueGone(cause) {
		return normalize(cause, op)
	}

	s.invalidate()

	return xerrors.Join(rt.ErrReceivingEndGone, normalize(cause, op))
}

// invalidate は、消えた queue の識別子を捨て、次の Provision が作り直す状態へ戻します。subscription は queue と
// 一緒に消えたとは限らないので、識別子を残して解除の対象にします。
func (s *subscription) invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.queueURL, s.queueARN, s.ready = "", "", false
}

func (s *subscription) provision(ctx context.Context, name string) error {
	created, err := s.sqs.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: awssdk.String(name)})
	if err != nil {
		s.unconfirmed = true

		return normalize(err, "create instance queue")
	}

	url := awssdk.ToString(created.QueueUrl)
	if url == "" {
		s.unconfirmed = true

		return xerrors.Wrap(apperror.ErrUnavailable, "create instance queue: empty QueueUrl")
	}

	s.queueURL = url

	got, err := s.sqs.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       awssdk.String(s.queueURL),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	if err != nil {
		return normalize(err, "resolve instance queue arn")
	}

	s.queueARN = got.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]
	if s.queueARN == "" {
		return xerrors.Wrap(apperror.ErrUnavailable, "resolve instance queue arn: empty QueueArn")
	}

	attrs, err := s.attrs.Build(s.queueARN)
	if err != nil {
		return err
	}

	if len(attrs) > 0 {
		if _, err := s.sqs.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
			QueueUrl: awssdk.String(s.queueURL), Attributes: attrs,
		}); err != nil {
			return normalize(err, "set instance queue attributes")
		}
	}

	sub, err := s.sns.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn:              awssdk.String(s.target.TopicARN),
		Protocol:              awssdk.String(subscriptionProtocol),
		Endpoint:              awssdk.String(s.queueARN),
		ReturnSubscriptionArn: true,
	})
	if err != nil {
		s.unconfirmed = true

		return normalize(err, "subscribe instance queue")
	}

	s.subscriptionARN = awssdk.ToString(sub.SubscriptionArn)
	if s.subscriptionARN == "" {
		s.unconfirmed = true

		return xerrors.Wrap(apperror.ErrUnavailable, "subscribe instance queue: empty SubscriptionArn")
	}

	if _, err := s.sns.SetSubscriptionAttributes(ctx, &sns.SetSubscriptionAttributesInput{
		SubscriptionArn: awssdk.String(s.subscriptionARN),
		AttributeName:   awssdk.String(attrRawMessageDelivery),
		AttributeValue:  awssdk.String("true"),
	}); err != nil {
		return normalize(err, "enable raw message delivery")
	}

	return nil
}

func (s *subscription) teardown(ctx context.Context) error {
	s.ready = false

	var errs []error

	if err := s.unsubscribe(ctx); err != nil {
		errs = append(errs, err)
	}

	if s.queueURL != "" {
		if _, err := s.sqs.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: awssdk.String(s.queueURL)}); err != nil {
			errs = append(errs, normalize(err, "delete instance queue"))
		} else {
			s.queueURL, s.queueARN = "", ""
		}
	}

	if len(errs) == 0 && !s.unconfirmed {
		s.instanceID = ""
	}

	return xerrors.Join(errs...)
}

// unsubscribe は、覚えている subscription を解除します。既に無ければ解除できたものとして扱い、失敗すれば識別子を残します。
func (s *subscription) unsubscribe(ctx context.Context) error {
	if s.subscriptionARN == "" {
		return nil
	}

	_, err := s.sns.Unsubscribe(ctx, &sns.UnsubscribeInput{SubscriptionArn: awssdk.String(s.subscriptionARN)})
	if err != nil && !subscriptionGone(err) {
		return normalize(err, "unsubscribe instance queue")
	}

	s.subscriptionARN = ""

	return nil
}

// subscriptionGone は、subscription が既に無いことを示す失敗かを返します。
func subscriptionGone(err error) bool {
	var notFound *snstypes.NotFoundException
	if xerrors.As(err, &notFound) {
		return true
	}

	var api smithy.APIError

	return xerrors.As(err, &api) && api.ErrorCode() == nonExistentSubscriptionCode
}

// currentQueueURL は、Provision 済みの queue URL を返します。Provision が完了していなければ ErrReceivingEndGone です。
func (s *subscription) currentQueueURL() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.ready {
		// 未 provision も同じ sentinel に畳む — 分けると復旧経路が割れる（README の Port mapping）。
		return "", rt.ErrReceivingEndGone
	}

	return s.queueURL, nil
}

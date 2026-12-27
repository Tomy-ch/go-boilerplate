package aws

import (
	"context"
	"slices"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

// nonExistentQueueCode は、受信先が無いことを表す旧来のエラーコードです。SDK はこれを型付きの
// QueueDoesNotExist へ写像しません。
const nonExistentQueueCode = "AWS.SimpleQueueService.NonExistentQueue"

var errListingStalled = xerrors.New("listing did not advance")

var _ rt.OrphanReclaimer = (*reclaimer)(nil)

// reclaimer は、rt.OrphanReclaimer の SNS / SQS 実装です。subscription は自分で組み立てず topic の
// 一覧から引き当てます（ARN の組み立ては account id / region の推測になり、emulator と production で
// 食い違う）。
type reclaimer struct {
	sns    SNSAPI
	sqs    SQSAPI
	target SubscriptionTarget
	tracer observability.LayerTracer
}

type orphanSubscription struct {
	arn   string
	queue string
}

// NewOrphanReclaimer は、target の topic と queue 名の規則に対する OrphanReclaimer を返します。
func NewOrphanReclaimer(
	snsAPI SNSAPI, sqsAPI SQSAPI, target SubscriptionTarget, tf observability.TracerFactory,
) rt.OrphanReclaimer {
	return &reclaimer{sns: snsAPI, sqs: sqsAPI, target: target, tracer: tf.Infra()}
}

// Reclaim は、id の instance が残した受信先を削除してから登録を解除します。既に無いものは成功として扱います。
// 列挙が途中で失敗しても、見つけた登録と設定から導ける名前で回収を続け、失敗をまとめて返します。
// 削除できなかった受信先の登録は残します（README の Port mapping / Reclaim）。
func (r *reclaimer) Reclaim(ctx context.Context, id rt.InstanceID) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	configured, err := QueueName(r.target.QueuePrefix, id)
	if err != nil {
		return err
	}

	var errs []error

	found, err := r.listSubscriptions(ctx, id)
	if err != nil {
		errs = append(errs, err)
	}

	remaining := make(map[string]struct{})

	for _, name := range candidateQueues(configured, found) {
		if err := r.deleteQueue(ctx, name); err != nil {
			errs = append(errs, err)
			remaining[name] = struct{}{}
		}
	}

	for _, sub := range found {
		if _, kept := remaining[sub.queue]; kept {
			continue
		}

		if err := r.unsubscribe(ctx, sub.arn); err != nil {
			errs = append(errs, err)
		}
	}

	return xerrors.Join(errs...)
}

// listSubscriptions は、id の instance の受信先を指す登録をすべて返します。途中で失敗しても、
// それまでに見つけた登録をエラーと一緒に返します。
func (r *reclaimer) listSubscriptions(ctx context.Context, id rt.InstanceID) ([]orphanSubscription, error) {
	var (
		found []orphanSubscription
		token *string
	)

	seen := make(map[string]struct{})

	for {
		out, err := r.sns.ListSubscriptionsByTopic(ctx, &sns.ListSubscriptionsByTopicInput{
			TopicArn:  awssdk.String(r.target.TopicARN),
			NextToken: token,
		})
		if err != nil {
			return found, normalize(err, "list subscriptions by topic")
		}

		for _, s := range out.Subscriptions {
			name := queueNameFromEndpoint(awssdk.ToString(s.Endpoint))
			if queueBelongsTo(name, id) {
				found = append(found, orphanSubscription{arn: awssdk.ToString(s.SubscriptionArn), queue: name})
			}
		}

		// GoAWS は最後のページで空文字への非 nil ポインタを返すので、空文字も終端として扱う。
		next := awssdk.ToString(out.NextToken)
		if next == "" {
			return found, nil
		}

		if _, repeated := seen[next]; repeated {
			return found, xerrors.Join(
				apperror.ErrUnavailable, xerrors.Wrap(errListingStalled, "list subscriptions by topic"),
			)
		}

		seen[next] = struct{}{}
		token = out.NextToken
	}
}

// unsubscribe は、arn の登録を解除します。既に無い登録と、確認待ちで解除できない登録には何もしません。
func (r *reclaimer) unsubscribe(ctx context.Context, arn string) error {
	if !isUnsubscribable(arn) {
		return nil
	}

	_, err := r.sns.Unsubscribe(ctx, &sns.UnsubscribeInput{SubscriptionArn: awssdk.String(arn)})
	if err != nil && !subscriptionGone(err) {
		return normalize(err, "unsubscribe orphan queue")
	}

	return nil
}

// deleteQueue は、name の受信先を削除します。既に無ければ何もしません。
func (r *reclaimer) deleteQueue(ctx context.Context, name string) error {
	out, err := r.sqs.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: awssdk.String(name)})
	if err != nil {
		if queueGone(err) {
			return nil
		}

		return normalize(err, "resolve orphan queue url")
	}

	if _, err := r.sqs.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: out.QueueUrl}); err != nil {
		if queueGone(err) {
			return nil
		}

		return normalize(err, "delete orphan queue")
	}

	return nil
}

// candidateQueues は、削除を試みる受信先の名前を重複なく昇順で返します。
func candidateQueues(configured string, found []orphanSubscription) []string {
	names := make([]string, 0, len(found)+1)
	names = append(names, configured)

	for _, sub := range found {
		names = append(names, sub.queue)
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// queueNameFromEndpoint は、登録の endpoint（queue ARN）から受信先の名前を返します。ARN の末尾要素が
// 名前で、名前自体に `:` は使えません。引けなければ空を返します。
func queueNameFromEndpoint(endpoint string) string {
	i := strings.LastIndex(endpoint, ":")
	if i < 0 || i == len(endpoint)-1 {
		return ""
	}

	return endpoint[i+1:]
}

// queueBelongsTo は、受信先の名前（`<prefix>-<instance id>`）が id の instance のものかを返します。
// prefix でなく識別子の側で引き当てます（旧 prefix の残骸にも届かせるため。README の Reclaim）。
func queueBelongsTo(name string, id rt.InstanceID) bool {
	return name != "" && strings.HasSuffix(name, "-"+string(id))
}

// isUnsubscribable は、SubscriptionArn が解除できる値かを返します。確認待ちの登録は ARN の代わりに
// "PendingConfirmation" を返し、それを渡すと Unsubscribe は失敗します。
func isUnsubscribable(arn string) bool {
	return arn != "" && strings.HasPrefix(arn, "arn:")
}

// queueGone は、受信先が既に無いことを示す失敗かを返します。成功と扱うか作り直しの契機と扱うかは呼び出し側が決めます。
//
// 型付きのエラーだけでは足りません。SDK が *QueueDoesNotExist を組み立てるのは応答のエラーコードが
// "QueueDoesNotExist" のときだけで、同じ意味を旧来のコード "AWS.SimpleQueueService.NonExistentQueue" で
// 返す substrate があります（GoAWS が該当）。コードも見ないと、受信先の消失が通常の一時障害に化けます。
func queueGone(err error) bool {
	var notExist *sqstypes.QueueDoesNotExist
	if xerrors.As(err, &notExist) {
		return true
	}

	var api smithy.APIError

	return xerrors.As(err, &api) && api.ErrorCode() == nonExistentQueueCode
}

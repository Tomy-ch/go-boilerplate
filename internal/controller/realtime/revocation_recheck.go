package realtime

import (
	"context"
	"time"

	"go-boilerplate/internal/logging"
	otelmetrics "go-boilerplate/internal/observability/metrics"
)

const (
	// revocationSettleDelay は、受信先を作ってから、作った直後の通知の欠落を拾う照合までの時間です。
	// 受信先の属性が効くまでの最大 60 秒より長く取ります（docs/design/realtime-delivery.md §2.5）。
	revocationSettleDelay = 90 * time.Second
	// revocationCheckTimeout は、1 回の照合に渡す期限です。1 件の読み取りの上限（dynamodbclient.CallTimeout）より長く取り、
	// 遅い読み取りも 1 回の中で終われるようにします。
	revocationCheckTimeout = 30 * time.Second
)

// revocationRecheck は、失効の照合をいつ走らせるかを決めます。照合は run の goroutine だけが行います。
type revocationRecheck struct {
	reconciler RevocationReconciler
	log        logging.Logger
	metrics    *otelmetrics.RealtimeMetrics
	retryDelay time.Duration
	// recreated は、受信先を作り直した合図です。照合の途中に何度作り直しても、次の 1 回にまとまります。
	recreated chan struct{}
}

func newRevocationRecheck(
	reconciler RevocationReconciler, log logging.Logger, metrics *otelmetrics.RealtimeMetrics, retryDelay time.Duration,
) *revocationRecheck {
	return &revocationRecheck{
		reconciler: reconciler, log: log, metrics: metrics, retryDelay: retryDelay, recreated: make(chan struct{}, 1),
	}
}

// receivingEndRecreated は、受信先を作り直したことを run へ伝えます。待ちません。
func (r *revocationRecheck) receivingEndRecreated() {
	select {
	case r.recreated <- struct{}{}:
	default:
	}
}

// run は、受信先を作り直した直後と、作って revocationSettleDelay が過ぎた後に、開いている接続を照合します。
// 照合が終わらなければ、残りを retryDelay の後にやり直します。作り直しの合図は、同時に来た 90 秒の予定より優先します。
// ctx 完了で返ります。
func (r *revocationRecheck) run(ctx context.Context) {
	settled := time.NewTimer(revocationSettleDelay)
	defer settled.Stop()

	retry := time.NewTimer(r.retryDelay)
	defer retry.Stop()
	retry.Stop()

	for {
		begin := false

		select {
		case <-ctx.Done():
			return
		case <-r.recreated:
			settled.Reset(revocationSettleDelay)

			begin = true
		case <-settled.C:
			if len(r.recreated) > 0 {
				continue
			}

			begin = true
		case <-retry.C:
		}

		if ctx.Err() != nil {
			return
		}

		if begin {
			r.reconciler.Begin()
		}

		if r.reconcile(ctx) {
			retry.Stop()
		} else {
			retry.Reset(r.retryDelay)
		}
	}
}

// reconcile は、残っている対象を照合し、すべて終わったかを返します。
func (r *revocationRecheck) reconcile(ctx context.Context) bool {
	checkCtx, cancel := context.WithTimeout(ctx, revocationCheckTimeout)
	defer cancel()

	err := r.reconciler.Reconcile(checkCtx)
	if err == nil {
		r.metrics.RevocationChecked(ctx, otelmetrics.RealtimeResultOK)

		return true
	}

	if ctx.Err() == nil {
		r.metrics.RevocationChecked(ctx, otelmetrics.RealtimeResultError)
		r.log.Error(ctx, "failed to check open connections against revocation records",
			logging.Error(logging.ErrorKey, err))
	}

	return false
}

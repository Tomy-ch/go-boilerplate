package realtime

import (
	"context"
	"time"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/clock"
)

const (
	// revocationSettleDelay は、受信先を作ってから、作った直後の通知の欠落を拾う照合までの時間です。
	// 受信先の属性が効くまでの最大 60 秒より長く取ります（docs/design/realtime-delivery.md §2.5）。
	revocationSettleDelay = 90 * time.Second
	// revocationCheckTimeout は、1 回の照合が受信を止める時間の上限です。
	revocationCheckTimeout = 5 * time.Second
)

// revocationRecheck は、失効の照合をいつ走らせるかを決めます。Run の loop だけが使います。
type revocationRecheck struct {
	reconciler RevocationReconciler
	clock      clock.Clock
	log        logging.Logger
	retryDelay time.Duration
	// settleAt は、対象を取り直して照合する予定の時刻です。ゼロ値なら予定はありません。
	settleAt time.Time
	// retryAt は、残った対象の照合をやり直す時刻です。ゼロ値なら残りはありません。
	retryAt time.Time
}

func newRevocationRecheck(
	reconciler RevocationReconciler, clk clock.Clock, log logging.Logger, retryDelay time.Duration,
) *revocationRecheck {
	return &revocationRecheck{reconciler: reconciler, clock: clk, log: log, retryDelay: retryDelay}
}

// scheduleSettled は、いま作られた受信先が落ち着いた後の照合を予定します。
func (r *revocationRecheck) scheduleSettled() {
	r.settleAt = r.clock.Now().Add(revocationSettleDelay)
}

func (r *revocationRecheck) start(ctx context.Context) {
	r.reconciler.Begin()
	r.reconcile(ctx)
}

func (r *revocationRecheck) runDue(ctx context.Context) {
	now := r.clock.Now()

	switch {
	case isDue(r.settleAt, now):
		r.settleAt = time.Time{}
		r.start(ctx)
	case isDue(r.retryAt, now):
		r.reconcile(ctx)
	}
}

func (r *revocationRecheck) reconcile(ctx context.Context) {
	r.retryAt = time.Time{}

	checkCtx, cancel := context.WithTimeout(ctx, revocationCheckTimeout)
	defer cancel()

	err := r.reconciler.Reconcile(checkCtx)
	if err == nil || ctx.Err() != nil {
		return
	}

	r.log.Error(ctx, "failed to check open connections against revocation records",
		logging.Error(logging.ErrorKey, err))
	r.retryAt = r.clock.Now().Add(r.retryDelay)
}

func isDue(at, now time.Time) bool {
	return !at.IsZero() && !now.Before(at)
}

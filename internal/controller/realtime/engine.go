package realtime

import (
	"context"
	"sync"
	"time"

	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

const (
	engineLoggerName = "realtime-consumer"

	// DefaultBatchSize は、1 回の受信で取り出す通知の上限です（受信先の上限 10 に揃える）。
	DefaultBatchSize = 10
	// DefaultErrorBackoff は、受信に失敗した後に次の受信まで待つ時間と、失効の照合に失敗した後にやり直すまでの時間の
	// 既定値です。
	DefaultErrorBackoff = 5 * time.Second
)

// Settings は、consumer engine のチューニング値です。ゼロ値は既定値に寄せます。
type Settings struct {
	// BatchSize は、1 回の受信で取り出す通知の上限です。
	BatchSize int
	// ErrorBackoff は、受信に失敗した後に待つ時間です。失効の照合をやり直すまでの時間にも使います。
	ErrorBackoff time.Duration
}

// Engine は、instance の受信先から通知を取り出し、種別ごとに sink へ渡して削除する常駐 engine です。
type Engine struct {
	sub         rt.InstanceSubscription
	reprovision Reprovisioner
	fanout      FanoutObserver
	wakeups     Waker
	revocations Revoker
	reconciler  RevocationReconciler
	sleeper     clock.Sleeper
	logging     logging.Logger
	tracer      observability.LayerTracer
	metrics     *otelmetrics.RealtimeMetrics
	set         Settings
}

// EngineDeps は、Engine が必要とする依存です。
type EngineDeps struct {
	Sub         rt.InstanceSubscription
	Reprovision Reprovisioner
	Fanout      FanoutObserver
	Wakeups     Waker
	Revocations Revoker
	Reconciler  RevocationReconciler
	Sleeper     clock.Sleeper
	Logging     logging.Logger
	Tracer      observability.TracerFactory
	Metrics     *otelmetrics.RealtimeMetrics
}

// NewEngine は、consumer engine を生成します。
func NewEngine(deps EngineDeps, set Settings) *Engine {
	if set.BatchSize <= 0 {
		set.BatchSize = DefaultBatchSize
	}

	if set.ErrorBackoff <= 0 {
		set.ErrorBackoff = DefaultErrorBackoff
	}

	return &Engine{
		sub:         deps.Sub,
		reprovision: deps.Reprovision,
		fanout:      deps.Fanout,
		wakeups:     deps.Wakeups,
		revocations: deps.Revocations,
		reconciler:  deps.Reconciler,
		sleeper:     deps.Sleeper,
		logging:     deps.Logging,
		tracer:      deps.Tracer.Controller(),
		metrics:     deps.Metrics,
		set:         set,
	}
}

// Run は、受信ループ本体です。ctx 完了まで常駐し、完了時に nil を返します。
// loop の意味論（受信失敗時の待機・削除順序・重複の扱い）は README の "Loop semantics (Run)" を参照。
func (e *Engine) Run(ctx context.Context) error {
	ctx, endSpan := e.tracer.Start(ctx)
	defer endSpan()

	log := e.logging.Named(engineLoggerName)
	recheck := newRevocationRecheck(e.reconciler, log, e.metrics, e.set.ErrorBackoff)

	// 照合は受信と並行に走らせる。直列にすると、読み取りが遅い間、届いている失効通知の処理まで遅れる。
	recheckCtx, stopRecheck := context.WithCancel(ctx)

	var rechecking sync.WaitGroup
	defer rechecking.Wait()
	defer stopRecheck()

	rechecking.Go(func() { recheck.run(recheckCtx) })

	for {
		if ctx.Err() != nil {
			return nil
		}

		batch, err := e.sub.Receive(ctx, e.set.BatchSize)
		e.fanout.ObserveFanout(err)

		if err != nil {
			if ctx.Err() != nil {
				return nil
			}

			log.Error(ctx, "failed to receive realtime notifications", logging.Error(logging.ErrorKey, err))
			if e.repairIfGone(ctx, log, err) {
				recheck.receivingEndRecreated()
			}

			if e.sleeper.Sleep(ctx, e.set.ErrorBackoff) != nil {
				return nil
			}

			continue
		}

		e.dispatch(ctx, log, batch)
	}
}

// repairIfGone は、受信先が使えないことを示す失敗なら作り直しを 1 度だけ試みます。ここでは再試行せず、
// 次の周回の受信失敗が再び呼びます（docs/design/realtime-delivery.md §2.5）。作り直せたら true を返します。
func (e *Engine) repairIfGone(ctx context.Context, log logging.Logger, cause error) bool {
	if !xerrors.Is(cause, rt.ErrReceivingEndGone) {
		return false
	}

	if err := e.reprovision.Reprovision(ctx); err != nil {
		if ctx.Err() != nil {
			return false
		}

		log.Error(ctx, "failed to reprovision the realtime receiving end", logging.Error(logging.ErrorKey, err))
		e.metrics.RecoveryExecuted(ctx, otelmetrics.RealtimeResultError)

		return false
	}

	log.Info(ctx, "reprovisioned the realtime receiving end")
	e.metrics.RecoveryExecuted(ctx, otelmetrics.RealtimeResultOK)

	return true
}

// dispatch は、1 回の受信分を種別ごとに sink へ渡し、渡し終えた通知を削除します。
func (e *Engine) dispatch(ctx context.Context, log logging.Logger, batch []rt.Notification) {
	if len(batch) == 0 {
		return
	}

	wakeups, revocations, unknown := coalesce(batch)
	if unknown > 0 {
		// 種別が読めない通知は誰も処理できず、残すと再配送され続けるので、記録して削除する。
		log.Warn(ctx, "discarding realtime notifications of unknown kind", logging.Int("count", unknown))
	}

	for streamID, upTo := range wakeups {
		e.wakeups.Wake(ctx, streamID, upTo)
	}

	for _, r := range revocations {
		e.revocations.Revoke(ctx, r.Subject, r.Destination)
	}

	for _, n := range batch {
		if err := e.sub.Delete(ctx, n); err != nil && ctx.Err() == nil {
			log.Error(ctx, "failed to delete realtime notification", logging.Error(logging.ErrorKey, err))
		}
	}
}

// coalesce は、1 回の受信分を種別ごとにまとめます。同じ stream の wakeup は最大の sequence 1 件に畳み、
// 失効通知はそのまま並べ、種別の無い通知は数だけ返します。
func coalesce(batch []rt.Notification) (map[rt.StreamID]rt.Sequence, []rt.Revocation, int) {
	wakeups := map[rt.StreamID]rt.Sequence{}
	revocations := make([]rt.Revocation, 0, len(batch))
	unknown := 0

	for _, n := range batch {
		switch n.Kind {
		case rt.KindWakeup:
			if cur, ok := wakeups[n.Wakeup.StreamID]; !ok || n.Wakeup.Sequence > cur {
				wakeups[n.Wakeup.StreamID] = n.Wakeup.Sequence
			}
		case rt.KindRevocation:
			revocations = append(revocations, n.Revocation)
		default:
			unknown++
		}
	}

	return wakeups, revocations, unknown
}

package stopgrace

import (
	"context"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// Start は、シグナル（ctx の終了）から切り離した context で start を呼びます。その context は、猶予の期限か Start が戻るときにだけ終わります。
// ctx がすでに終わっていれば、start を呼ばずにその理由を返します。
// 起動を終えたかを返します。停止の求めで起動をやめ、記録済みの失敗も期限切れも無いときは false と nil です。
// 起動に失敗すると、エラーは記録済みの失敗も含み、期限切れなら context.DeadlineExceeded も含みます。
func (g *Grace) Start(ctx context.Context, start func(context.Context) error) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}

	g.mu.Lock()
	g.signaled = ctx.Done()
	g.mu.Unlock()

	startCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()

	returned := make(chan struct{})
	watched := make(chan struct{})

	go func() {
		defer close(watched)
		g.cancelAtDeadline(ctx, returned, cancel)
	}()

	err := start(startCtx)
	returnedAt := time.Now()

	close(returned)
	<-watched

	if err == nil {
		return true, nil
	}

	expired, failures := g.expiredBy(returnedAt), g.recorded()
	// 引数の順は逆にしない。err に片付けの失敗が加わっていれば、理由だけとはみなさない。
	if !expired && len(failures) == 0 && xerrors.Is(stopRequestedError{}, err) {
		return false, nil
	}

	errs := []error{err}
	if expired {
		errs = append(errs, xerrors.Wrap(context.DeadlineExceeded, "stop grace expired before startup returned"))
	}

	for _, failure := range failures {
		if !xerrors.Is(err, failure) {
			errs = append(errs, failure)
		}
	}

	return false, xerrors.Join(errs...)
}

// cancelAtDeadline は、ctx の終了か猶予の開始を待ち、猶予の期限に cancel を呼びます。returned が閉じれば待たずに戻ります。
func (g *Grace) cancelAtDeadline(ctx context.Context, returned <-chan struct{}, cancel context.CancelFunc) {
	select {
	case <-returned:
		return
	case <-ctx.Done():
	case <-g.begun:
	}

	timer := time.NewTimer(time.Until(g.Begin()))
	defer timer.Stop()

	select {
	case <-returned:
	case <-timer.C:
		cancel()
	}
}

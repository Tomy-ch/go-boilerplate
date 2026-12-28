package lifecycle

import (
	"context"
	"slices"
	"time"
)

// constructionCleanup は、構築に失敗した app が登録済みの停止関数を呼ぶための fx.ErrorHandler です。
type constructionCleanup struct {
	// timeout は、片付け全体の期限です。
	timeout time.Duration
	stops   []func(ctx context.Context) error
	// sealed は、開始関数が登録され、以降の停止関数を片付けに加えないことを示します。
	// 開始の後を前提にする停止は、開始していないと終わらないことがあります（[SupervisedRunner]）。
	sealed bool
}

// HandleError は、登録の逆順に停止関数を 1 回だけ呼びます。呼び出し元には構築のエラーが返るので、停止関数のエラーは返しません。
func (c *constructionCleanup) HandleError(error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	stops := c.stops
	c.stops = nil
	for _, stop := range slices.Backward(stops) {
		_ = stop(ctx)
	}
}

// cleanupRegistrar は、登録された停止関数を cleanup にも覚えさせる Registrar です。
type cleanupRegistrar struct {
	Registrar
	cleanup *constructionCleanup
}

func (r cleanupRegistrar) RegisterStart(start func(ctx context.Context) error) {
	r.cleanup.sealed = true
	r.Registrar.RegisterStart(start)
}

func (r cleanupRegistrar) RegisterStop(stop func(ctx context.Context) error) {
	if !r.cleanup.sealed {
		r.cleanup.stops = append(r.cleanup.stops, stop)
	}
	r.Registrar.RegisterStop(stop)
}

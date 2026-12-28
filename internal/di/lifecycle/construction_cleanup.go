package lifecycle

import (
	"context"
	"slices"
	"time"

	"go-boilerplate/internal/logging"
)

// maxConstructionCleanupTime は、構築の失敗で呼ぶ停止関数へ渡す context の、期限の上限です。
const maxConstructionCleanupTime = 10 * time.Second

// constructionCleanup は、構築に失敗した app が登録済みの停止関数を呼ぶための fx.ErrorHandler です。
type constructionCleanup struct {
	log logging.Logger
	// timeout は、片付け全体の期限です。
	timeout time.Duration
	stops   []func(ctx context.Context) error
	// sealed は、開始関数が登録され、以降の停止関数を片付けに加えないことを示します。
	// 開始の後を前提にする停止は、開始していないと期限まで戻らないことがあります（[SupervisedRunner]）。
	sealed bool
}

// cleanupRegistrar は、登録された停止関数を cleanup にも覚えさせる Registrar です。
type cleanupRegistrar struct {
	Registrar

	cleanup *constructionCleanup
}

// HandleError は、登録の逆順に停止関数を 1 回だけ呼びます。停止関数のエラーは、呼び出し元へ返せないのでログに残します。
func (c *constructionCleanup) HandleError(error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	stops := c.stops
	c.stops = nil
	for _, stop := range slices.Backward(stops) {
		if err := stop(ctx); err != nil {
			c.log.Named("lifecycle.constructionCleanup").
				Error(ctx, "failed to release a resource after construction failed", logging.Error(logging.ErrorKey, err))
		}
	}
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

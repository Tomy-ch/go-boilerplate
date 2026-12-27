package lifecycle

import (
	"context"
)

// SupervisedRunner は、detached goroutine で常駐する background runner を fx ライフサイクルへ
// 結線する共通プリミティブです。
//
//   - OnStart: [SupervisedRunner.OnStartAux]（任意）を同期実行し、成功したら [SupervisedRunner.Body] を
//     goroutine で起動する（Body の完了は待たない）。失敗したら Body を起動せず、そのエラーを返す。
//   - OnStop:  実行 context をキャンセルし、Body の完了を stopCtx（grace）の範囲で待ち、
//     その後 [SupervisedRunner.OnStopAux]（任意）を実行する。
//
// Body に渡される実行 context は startCtx とは独立しており、OnStop でのみキャンセルされます（detached）。
type SupervisedRunner struct {
	// Body は、background ループ本体です。渡される context は OnStop でキャンセルされます。
	// nil の場合は何も起動しません。
	Body func(ctx context.Context)
	// OnStartAux は、Body 起動前に OnStart 内で同期実行される任意の処理です（例: health listener 起動）。
	// 失敗を返すときは、途中で確保した資源を自分で解放します（開始に失敗した runner の停止は呼ばれません）。
	OnStartAux func(ctx context.Context) error
	// OnStopAux は、Body の完了を待った後に実行される任意の処理です（例: health listener 停止）。
	// 猶予が切れたときは、Body の完了前に実行されます。
	// 引数の stopCtx は OnStop の grace context です。
	OnStopAux func(stopCtx context.Context)
}

// Register は、SupervisedRunner を reg のライフサイクルへ登録します。
func (s SupervisedRunner) Register(reg Registrar) {
	start, stop := s.Bind()
	reg.RegisterStart(start)
	reg.RegisterStop(stop)
}

// Bind は、SupervisedRunner の start / stop 関数を返します。順序を呼び出し側で決めたいときに使い、
// Register はこれを 1 組ずつ登録します。1 度の Bind で返る組は 1 つの実行 context を共有するので、
// start は 1 回だけ呼びます。
func (s SupervisedRunner) Bind() (func(ctx context.Context) error, func(ctx context.Context) error) {
	// 実行 context は startCtx に紐づけない（[SupervisedRunner] の detached 契約）。
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	start := func(startCtx context.Context) error {
		if s.OnStartAux != nil {
			if err := s.OnStartAux(startCtx); err != nil {
				cancel()
				close(done)
				return err
			}
		}
		go func() {
			defer close(done)
			if s.Body != nil {
				s.Body(runCtx)
			}
		}()
		return nil
	}

	stop := func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
		case <-stopCtx.Done():
		}
		if s.OnStopAux != nil {
			s.OnStopAux(stopCtx)
		}
		return nil
	}

	return start, stop
}

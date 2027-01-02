//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package lifecycle は、fx.Lifecycle を抽象化するテスト可能な Registrar インターフェースと、バックグラウンドランナーを fx ライフサイクルへ結線する SupervisedRunner プリミティブを提供します。
package lifecycle

import (
	"context"

	"go.uber.org/fx"
)

// Registrar は、開始およびシャットダウン処理を登録するためのインターフェースです。
type Registrar interface {
	// RegisterStart は、アプリケーションの開始時に実行される関数を登録します。
	RegisterStart(start func(ctx context.Context) error)
	// RegisterStop は、アプリケーションのシャットダウン時に実行される関数を登録します。
	// [Module] が提供する Registrar は、fx.Invoke の失敗で構築が終わると、最初の RegisterStart より前に
	// 登録した関数を呼びます。
	RegisterStop(stop func(ctx context.Context) error)
}

// lifecycleRegistrar は、fx.Lifecycleを使用して開始およびシャットダウンフックを登録する実装です。
type lifecycleRegistrar struct {
	lc fx.Lifecycle
}

// NewLifecycleRegistrar は、fx.Lifecycle を用いて Registrar の実装を提供します。
func NewLifecycleRegistrar(lc fx.Lifecycle) Registrar {
	return lifecycleRegistrar{lc: lc}
}

func (r lifecycleRegistrar) RegisterStart(start func(ctx context.Context) error) {
	r.lc.Append(fx.Hook{
		OnStart: start,
	})
}

func (r lifecycleRegistrar) RegisterStop(stop func(ctx context.Context) error) {
	r.lc.Append(fx.Hook{
		OnStop: stop,
	})
}

// Package hook は、outbox relay engine のライフサイクルフックを提供します。
package hook

import (
	"context"

	outboxengine "go-boilerplate/internal/controller/outbox"
	"go-boilerplate/internal/di/lifecycle"
)

// StopGrace は、プロセスの停止の猶予のうち、relay の起動が使う部分です。
type StopGrace interface {
	// StopRequested は、停止を求められていれば、engine を起動せずに片付ける理由を返します。求められていなければ nil です。
	StopRequested() error
}

// RegisterRelayHooks は、relay engine の poll ループを fx ライフサイクルに結線します。
// 起動の直前に停止を求められていれば、engine を起動せず、その理由を返します。
// 起動・停止契約は [lifecycle.SupervisedRunner] に従います。
func RegisterRelayHooks(reg lifecycle.Registrar, engine *outboxengine.Engine, grace StopGrace) {
	lifecycle.SupervisedRunner{
		OnStartAux: func(context.Context) error { return grace.StopRequested() },
		Body:       func(ctx context.Context) { _ = engine.Run(ctx) },
	}.Register(reg)
}

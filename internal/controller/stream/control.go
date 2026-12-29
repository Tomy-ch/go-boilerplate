package stream

import (
	"go-boilerplate/internal/controller/stream/gen"
)

// control 指示の構築子。action と reason の対応はここが唯一の定義で、client 契約
// （docs/design/realtime-delivery.md §4.3）の reason code に 1 対 1 で対応します。
// STREAM_RECOVERY_FAILED は意図的に現れません（README「Reason codes this package sends」参照）。

// reconnectControl は、instance が停止に入ったので繋ぎ直すよう伝えます。
func reconnectControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.RECONNECT, Reason: gen.SERVERDRAINING}
}

// retryLaterControl は、送出が追いつかないので間を置いて繋ぎ直すよう伝えます。
func retryLaterControl() gen.ControlEvent {
	ms := int(retryAfterHint.Milliseconds())

	return gen.ControlEvent{Action: gen.RETRYLATER, Reason: gen.TEMPORARILYOVERLOADED, RetryAfterMs: &ms}
}

// reauthenticateControl は、接続の寿命が尽きたので新しい ticket で繋ぎ直すよう伝えます。
func reauthenticateControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.REAUTHENTICATE, Reason: gen.AUTHREFRESHREQUIRED}
}

// resyncControl は、cursor の続きが EventLog に無いので正本を取り直すよう伝えます。
func resyncControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.RESYNC, Reason: gen.CURSORTOOOLD}
}

// stopControl は、権利が取り下げられたので繋ぎ直さないよう伝えます。
func stopControl() gen.ControlEvent {
	return gen.ControlEvent{Action: gen.STOP, Reason: gen.AUTHORIZATIONREVOKED}
}

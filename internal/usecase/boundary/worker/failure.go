//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package worker

import "context"

// FailureHandler は、永久失敗（Permanent）メッセージの退避先 seam（dead-letter）です。
// engine は Permanent と分類したメッセージを Fail へ流してから、source を Ack で除去します。
// 停止の期限を過ぎていれば Ack せず、退避したメッセージも再配送され得ます。
type FailureHandler interface {
	// Fail は、永久失敗メッセージを退避先へ送ります。cause は分類のもとになったエラーです。
	// キャンセル済みの ctx では送り始めず、送信中もキャンセルに応じて戻ります。
	Fail(ctx context.Context, m Message, cause error) error
}

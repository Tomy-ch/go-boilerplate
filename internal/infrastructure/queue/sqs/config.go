// Package sqs は、worker seam（Consumer / FailureHandler）と outbox の publish 境界
// （Publisher）の AWS SQS 実装を提供します。
//
// 本パッケージの配線は、サンプル削除で外れる形に限ります（SQS の知識を本パッケージと
// それを選ぶ配線だけに閉じ込めるため。ADR-0056 (broker-sdk-isolation-measured-as-coupling) の E3）。本番利用時は integrator が、受信側を WorkerModule へ
// 配線し、送出側を outbox の publish 先として選びます。詳細は README.md を参照。
package sqs

import (
	"fmt"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"
)

const (
	// maxWaitTimeSeconds は、SQS が受け付ける long-poll の待機秒数の上限です。
	maxWaitTimeSeconds = 20
	// maxVisibilityTimeoutSeconds は、受信から数えた可視性タイムアウトの上限（12 時間）です。
	maxVisibilityTimeoutSeconds = 43200
	maxVisibilityTimeout        = maxVisibilityTimeoutSeconds * time.Second
)

// ErrInvalidConfig は、[Config.Validate] が検出した設定の不整合を示すエラーです。
var ErrInvalidConfig = xerrors.Wrap(apperror.ErrInvalidArgument, "invalid sqs config")

// Config は、SQS Consumer の adapter 固有設定です（engine-core の WorkerConfig とは分離）。
type Config struct {
	// QueueURL は、consume 対象キューの URL です。
	QueueURL string
	// DLQURL は、DLQ の URL です。空の場合は DLQ の滞留量を取得しません。
	DLQURL string
	// MaxMessages は、ReceiveMessage の最大取得件数です（SQS の上限は 10）。
	MaxMessages int32
	// WaitTimeSeconds は、long-poll の待機秒数です（0〜20）。0 はキュー側の設定に委ねます。
	WaitTimeSeconds int32
	// VisibilityTimeout は、受信メッセージの可視性タイムアウト秒数です（0〜43200）。0 はキュー側の設定に委ねます。
	VisibilityTimeout int32
}

// Validate は、待機・可視性・延長の周期が SQS の範囲に合わなければ [ErrInvalidConfig] を返します。
// extendInterval は可視性を延長する周期（0 以下で延長無効）、extendFactor は延長で要求する長さの周期に対する倍率（1 以上）です。
//
// 延長について見るのは、処理待ちや通信の遅れを除いた、最初の 1 回の必要条件だけです。
// VisibilityTimeout が 0 のときは可視性の長さが分からないため、周期との大小は検証しません。
func (c Config) Validate(extendInterval time.Duration, extendFactor int) error {
	if c.WaitTimeSeconds < 0 || c.WaitTimeSeconds > maxWaitTimeSeconds {
		return xerrors.Wrap(ErrInvalidConfig, fmt.Sprintf(
			"wait time (%ds) must be between 0 and %ds", c.WaitTimeSeconds, maxWaitTimeSeconds,
		))
	}
	if c.VisibilityTimeout < 0 || c.VisibilityTimeout > maxVisibilityTimeoutSeconds {
		return xerrors.Wrap(ErrInvalidConfig, fmt.Sprintf(
			"visibility timeout (%ds) must be between 0 and %ds", c.VisibilityTimeout, maxVisibilityTimeoutSeconds,
		))
	}
	if extendInterval <= 0 {
		return nil
	}

	visibility := time.Duration(c.VisibilityTimeout) * time.Second
	if visibility > 0 && extendInterval >= visibility {
		return xerrors.Wrap(ErrInvalidConfig, fmt.Sprintf(
			"extend interval (%s) must be shorter than visibility timeout (%s)", extendInterval, visibility,
		))
	}
	if !extendable(extendInterval, extendFactor) {
		return xerrors.Wrap(ErrInvalidConfig, fmt.Sprintf(
			"extend interval (%s) plus its %dx extension must be shorter than %s",
			extendInterval, extendFactor, maxVisibilityTimeout,
		))
	}
	return nil
}

func extendable(interval time.Duration, factor int) bool {
	// 乗算が桁あふれすると上限を通り抜けるため、先に除算で確かめる。
	if factor < 1 || time.Duration(factor) > (maxVisibilityTimeout-1)/interval {
		return false
	}
	extension := time.Duration(visibilitySeconds(interval*time.Duration(factor))) * time.Second
	return interval+extension < maxVisibilityTimeout
}

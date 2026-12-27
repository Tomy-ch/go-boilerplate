// Package testkit は、worker seam（Consumer / FailureHandler）の in-memory テストダブルを提供します。
// 実 broker 無しで engine の不変条件テストを green にするための 2nd impl です（SDK 非依存）。
package testkit

import (
	"context"
	"sync"
	"time"

	"go-boilerplate/internal/usecase/boundary/worker"
)

var (
	_ worker.Consumer       = (*Fake)(nil)
	_ worker.FailureHandler = (*Fake)(nil)
)

// FailedRecord は、FailureHandler.Fail の呼び出し記録です（テスト検証用）。
type FailedRecord struct {
	Message worker.Message
	Cause   error
}

// Fake は、worker.Consumer と worker.FailureHandler を実装する in-memory テストダブルです。
// メッセージの投入・再配送・失敗注入と、Ack/Nack/Extend/Fail の呼び出し記録を提供します。
// キャンセル済みの ctx で呼ぶと、記録も状態の変更もせずに ctx.Err() を返します。
type Fake struct {
	mu sync.Mutex

	queue    []worker.Message          // 受信待ちのメッセージ
	inflight map[string]worker.Message // 受信済み・Ack/Nack 待ち（ID キー）
	delivery map[string]int            // ID ごとの配送回数（再配送で増加）

	acked        []string
	nacked       []string
	extends      map[string]int           // ID ごとの Extend 呼び出し回数
	extendErr    error                    // 設定時、Extend が常にこのエラーを返す
	nackBackoffs map[string]time.Duration // ID ごとの NackWithBackoff 遅延（最後の値）
	failed       []FailedRecord

	receiveErrs []error       // 注入された Receive エラー（先頭から消費）
	notify      chan struct{} // long-poll 起床用のブロードキャスト
}

// NewFake は、空の Fake を生成します。
func NewFake() *Fake {
	return &Fake{
		inflight:     make(map[string]worker.Message),
		delivery:     make(map[string]int),
		extends:      make(map[string]int),
		nackBackoffs: make(map[string]time.Duration),
		notify:       make(chan struct{}),
	}
}

// Receive は、最大 limit 件を取得します。キューが空の場合は投入 or ctx 完了までブロックします。
func (f *Fake) Receive(ctx context.Context, limit int) ([]worker.Message, error) {
	for {
		f.mu.Lock()
		if err := ctx.Err(); err != nil {
			f.mu.Unlock()
			return nil, err
		}
		if len(f.receiveErrs) > 0 {
			err := f.receiveErrs[0]
			f.receiveErrs = f.receiveErrs[1:]
			f.mu.Unlock()
			return nil, err
		}
		if len(f.queue) > 0 {
			n := min(limit, len(f.queue))
			out := make([]worker.Message, 0, n)
			for range n {
				m := f.queue[0]
				f.queue = f.queue[1:]
				f.delivery[m.ID]++
				m.ReceiveCount = f.delivery[m.ID]
				f.inflight[m.ID] = m
				out = append(out, m)
			}
			f.mu.Unlock()
			return out, nil
		}
		notify := f.notify
		f.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-notify:
			// メッセージ投入 or 再配送で起床。ループ先頭で再評価する。
		}
	}
}

// Ack は、メッセージを in-flight から除去し、記録します。
func (f *Fake) Ack(ctx context.Context, m worker.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	delete(f.inflight, m.ID)
	f.acked = append(f.acked, m.ID)
	return nil
}

// Nack は、メッセージを即時に再配送（キュー末尾へ戻す）し、記録します。
func (f *Fake) Nack(ctx context.Context, m worker.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.nackLocked(m)
	return nil
}

// NackWithBackoff は、要求された遅延 d を記録したうえでメッセージを再配送します。
// in-memory fake は実時間の遅延は模さず、d の記録のみ行います（テストで NackBackoffOf により検証）。
func (f *Fake) NackWithBackoff(ctx context.Context, m worker.Message, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.nackBackoffs[m.ID] = d
	f.nackLocked(m)
	return nil
}

// Extend は、Extend の呼び出し回数を記録します（可視性の実時間延長は模さない）。
// SetExtendErr でエラーが設定されている場合はそのエラーを返します。
func (f *Fake) Extend(ctx context.Context, m worker.Message, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.extends[m.ID]++
	return f.extendErr
}

// Fail は、FailureHandler としての退避を記録します。
func (f *Fake) Fail(ctx context.Context, m worker.Message, cause error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.failed = append(f.failed, FailedRecord{Message: m, Cause: cause})
	return nil
}

// --- テスト操作・検証用ヘルパー ---

// Enqueue は、メッセージをキューに投入します。
func (f *Fake) Enqueue(msgs ...worker.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue = append(f.queue, msgs...)
	f.signal()
}

// FailReceiveOnce は、次回以降の Receive で返すエラーを 1 件キューイングします（複数回呼べば順に消費）。
func (f *Fake) FailReceiveOnce(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.receiveErrs = append(f.receiveErrs, err)
	f.signal()
}

// SetExtendErr は、以降の Extend が常に返すエラーを設定します。
func (f *Fake) SetExtendErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extendErr = err
}

// AckedIDs は、Ack されたメッセージ ID の一覧（呼び出し順）を返します。
func (f *Fake) AckedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.acked...)
}

// NackedIDs は、Nack されたメッセージ ID の一覧（呼び出し順）を返します。
func (f *Fake) NackedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.nacked...)
}

// ExtendCount は、指定 ID の Extend 呼び出し回数を返します。
func (f *Fake) ExtendCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.extends[id]
}

// NackBackoffOf は、指定 ID に対し NackWithBackoff で要求された遅延を返します（未記録は 0）。
func (f *Fake) NackBackoffOf(id string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nackBackoffs[id]
}

// NackBackoffApplied は、指定 ID に対し NackWithBackoff が呼ばれたかを返します。
// full jitter で遅延が 0 になり得るため、遅延値ではなく呼び出し有無で判定します。
func (f *Fake) NackBackoffApplied(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.nackBackoffs[id]
	return ok
}

// Failed は、Fail の呼び出し記録（呼び出し順）を返します。
func (f *Fake) Failed() []FailedRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FailedRecord(nil), f.failed...)
}

// QueueLen は、受信待ちのメッセージ数を返します。
func (f *Fake) QueueLen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queue)
}

// InflightLen は、受信済み・未 Ack/Nack のメッセージ数を返します。
func (f *Fake) InflightLen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.inflight)
}

// nackLocked は、メッセージを再配送し記録します（呼び出し側で mu ロック済み）。
func (f *Fake) nackLocked(m worker.Message) {
	delete(f.inflight, m.ID)
	f.nacked = append(f.nacked, m.ID)
	f.queue = append(f.queue, m)
	f.signal()
}

// signal は、long-poll 中の Receive を起床させます。呼び出しは mu ロック下で行います。
func (f *Fake) signal() {
	close(f.notify)
	f.notify = make(chan struct{})
}

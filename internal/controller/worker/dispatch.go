package worker

import (
	"context"
	"sync"

	"go-boilerplate/internal/usecase/boundary/worker"
)

// delivery は、受信した 1 件のメッセージと、それが属する試行です。
type delivery struct {
	msg   worker.Message
	probe *probeBatch // 通常の受信なら nil

	stopExtend func() // 受信の直後に始めた可視性の延長を止め、通信中の Extend を待つ。何回呼んでもよい
}

// keyedDispatcher は、PartitionKey ごとにメッセージを直列化しつつ全体並列で処理します（B3）。
//   - PartitionKey が空: そのまま並列に proc を起動。
//   - PartitionKey が非空: key ごとの単一 goroutine が FIFO で proc を順次実行。
//
// in-flight トークンは呼び出し側（poll loop）が dispatch 前に取得済みで、proc が解放します。
type keyedDispatcher struct {
	mu      sync.Mutex
	runners map[string]*keyRunner
	buffer  int
	proc    func(ctx context.Context, d delivery)
}

type keyRunner struct {
	ch      chan delivery
	pending int
}

// newKeyedDispatcher は、keyedDispatcher を生成します。buffer は key ごとのキュー長です。
func newKeyedDispatcher(buffer int, proc func(ctx context.Context, d delivery)) *keyedDispatcher {
	return &keyedDispatcher{
		runners: make(map[string]*keyRunner),
		buffer:  buffer,
		proc:    proc,
	}
}

// dispatch は、メッセージを並列 or key 直列で処理へ回します。
func (kd *keyedDispatcher) dispatch(ctx context.Context, d delivery) {
	if d.msg.PartitionKey == "" {
		go kd.proc(ctx, d)
		return
	}

	kd.mu.Lock()
	r, ok := kd.runners[d.msg.PartitionKey]
	if !ok {
		r = &keyRunner{ch: make(chan delivery, kd.buffer)}
		kd.runners[d.msg.PartitionKey] = r
		go kd.runKey(ctx, d.msg.PartitionKey, r)
	}
	r.pending++
	kd.mu.Unlock()

	r.ch <- d
}

// runKey は、特定 key のメッセージを FIFO で順次処理し、滞留が無くなれば自身を破棄します。
func (kd *keyedDispatcher) runKey(ctx context.Context, key string, r *keyRunner) {
	for {
		d := <-r.ch
		kd.proc(ctx, d)

		kd.mu.Lock()
		r.pending--
		if r.pending == 0 {
			delete(kd.runners, key)
			kd.mu.Unlock()
			return
		}
		kd.mu.Unlock()
	}
}

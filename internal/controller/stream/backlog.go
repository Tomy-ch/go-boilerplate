package stream

import (
	"sync"
	"time"

	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

// wakeupBatch は、まとめて追いつく通知の一群です。ゼロ値は、通知が無いことを表します。
type wakeupBatch struct {
	// upTo は、一群が伝えてきた最大の位置です。
	upTo rt.Sequence
	// since は、一群の最初の通知を受けた時刻です。
	since time.Time
}

// backlog は、まだ読み始めていない通知を 1 つの一群に畳んで持ちます。
type backlog struct {
	mu sync.Mutex
	// read は、fetcher が読み終えた位置です。
	read rt.Sequence
	// pending は、待っている一群です。
	pending wakeupBatch
}

func (b wakeupBatch) empty() bool {
	return b.upTo == 0
}

// merge は、2 つの一群を、古いほうの時刻と先のほうの位置を持つ 1 つにまとめます。
func (b wakeupBatch) merge(other wakeupBatch) wakeupBatch {
	switch {
	case b.empty():
		return other
	case other.empty():
		return b
	}

	merged := wakeupBatch{upTo: max(b.upTo, other.upTo), since: b.since}
	if other.since.Before(b.since) {
		merged.since = other.since
	}

	return merged
}

// note は、位置が upTo まで進んだという通知を加えます。既に読んだ位置の通知は加えません。
func (b *backlog) note(upTo rt.Sequence) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if upTo <= b.read {
		return
	}

	b.pending = b.pending.merge(wakeupBatch{upTo: upTo, since: time.Now()})
}

// advance は、read まで読み終えたことを記録し、それで追いついた一群を捨てます。
func (b *backlog) advance(read rt.Sequence) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.read = read
	if b.pending.upTo <= read {
		b.pending = wakeupBatch{}
	}
}

// take は、待っている一群を取り出します。以降の通知は次の一群になります。
func (b *backlog) take() wakeupBatch {
	b.mu.Lock()
	defer b.mu.Unlock()

	taken := b.pending
	b.pending = wakeupBatch{}

	return taken
}

// waiting は、まだ読み始めていない通知があるかどうかを返します。
func (b *backlog) waiting() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	return !b.pending.empty()
}

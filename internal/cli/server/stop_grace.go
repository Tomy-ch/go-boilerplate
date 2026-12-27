package server

import (
	"sync"
	"time"
)

// StopGrace は、プロセスに 1 つだけ持つ停止の猶予です。最初の Begin か Fail で期限が決まり、以後は延びません。
// 起動の残り・起動失敗後の巻き戻し・停止が、この 1 つの期限を分け合います。
type StopGrace struct {
	timeout time.Duration
	begun   chan struct{}

	mu       sync.Mutex
	deadline time.Time
	failures []error
}

// NewStopGrace は、長さ timeout の、まだ始まっていない猶予を返します。
func NewStopGrace(timeout time.Duration) *StopGrace {
	return &StopGrace{timeout: timeout, begun: make(chan struct{})}
}

// Begin は、猶予がまだなら始め、その期限を返します。
func (g *StopGrace) Begin() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.beginLocked()
}

// Fail は、起動または巻き戻しの失敗を記録し、猶予がまだなら始めます。
func (g *StopGrace) Fail(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.beginLocked()
	g.failures = append(g.failures, err)
}

// beginLocked は、mu を取った状態で呼ぶ Begin です。
func (g *StopGrace) beginLocked() time.Time {
	if g.deadline.IsZero() {
		g.deadline = time.Now().Add(g.timeout)
		close(g.begun)
	}

	return g.deadline
}

// expiredBy は、at の時点で期限に達していたかを返します。始まっていない猶予は期限に達しません。
func (g *StopGrace) expiredBy(at time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return !g.deadline.IsZero() && !at.Before(g.deadline)
}

// recorded は、これまでに記録した失敗を記録順に返します。
func (g *StopGrace) recorded() []error {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]error(nil), g.failures...)
}

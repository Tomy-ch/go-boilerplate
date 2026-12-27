// Package stopgrace は、起動・片付け・停止が分け合う 1 つの停止の猶予と、その中での起動を提供します。
package stopgrace

import (
	"context"
	"sync"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// Grace は、プロセスに 1 つだけ持つ停止の猶予です。最初の Begin か Fail で期限が決まり、以後は延びません。
// 起動の残り・起動失敗後の巻き戻し・停止が、この 1 つの期限を分け合います。
type Grace struct {
	timeout time.Duration
	begun   chan struct{}

	mu       sync.Mutex
	signaled func() error
	deadline time.Time
	failures []error
}

// stopRequestedError は、停止の求めで起動をやめた理由です。文言が同じだけの別のエラーと一致しないよう、専用の型にします。
type stopRequestedError struct{}

func (stopRequestedError) Error() string { return "stop requested before startup completed" }

// New は、長さ timeout の、まだ始まっていない猶予を返します。
func New(timeout time.Duration) *Grace {
	return &Grace{timeout: timeout, begun: make(chan struct{})}
}

// Begin は、猶予がまだなら始め、その期限を返します。
func (g *Grace) Begin() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.beginLocked()
}

// Fail は、起動または巻き戻しの失敗を記録し、猶予がまだなら始めます。
func (g *Grace) Fail(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.beginLocked()
	g.failures = append(g.failures, err)
}

// StopRequested は、猶予が始まっているか、Start に渡した ctx が終わっていれば、起動をやめて片付ける理由を返します。
// どちらでもなければ nil です。ctx が終わっていて猶予がまだなら、ここで始めます。
func (g *Grace) StopRequested() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.deadline.IsZero() {
		if g.signaled == nil || g.signaled() == nil {
			return nil
		}

		g.beginLocked()
	}

	return stopRequestedError{}
}

// Expired は、いま期限に達していれば context.DeadlineExceeded を含むエラーを返します。
func (g *Grace) Expired() error {
	if !g.expiredBy(time.Now()) {
		return nil
	}

	return xerrors.Wrap(context.DeadlineExceeded, "stop grace expired")
}

// beginLocked は、mu を取った状態で呼ぶ Begin です。
func (g *Grace) beginLocked() time.Time {
	if g.deadline.IsZero() {
		g.deadline = time.Now().Add(g.timeout)
		close(g.begun)
	}

	return g.deadline
}

// expiredBy は、at の時点で期限に達していたかを返します。
func (g *Grace) expiredBy(at time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return !g.deadline.IsZero() && !at.Before(g.deadline)
}

// recorded は、これまでに記録した失敗を記録順に返します。
func (g *Grace) recorded() []error {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]error(nil), g.failures...)
}

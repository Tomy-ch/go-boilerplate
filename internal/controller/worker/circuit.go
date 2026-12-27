package worker

import (
	"sync"
	"time"

	"go-boilerplate/pkg/backoff"
)

const (
	// phaseClosed は通常状態（通常 poll）。
	phaseClosed circuitPhase = iota
	// phaseOpen は intake 停止（cooldown 中は Receive を呼ばない）。
	phaseOpen
	// phaseHalfOpen は限定試行（probe 件だけ Receive）。
	phaseHalfOpen
)

// circuitPhase は、サーキットブレーカの状態です。
type circuitPhase int

// probeBatch は、Half-open で試す 1 回分の受信です。
type probeBatch struct {
	remaining int // 結果をまだ記録していない件数（circuit.mu で保護する）
}

// circuit は、下流失敗継続時に intake を止める 3 状態サーキットブレーカです。
type circuit struct {
	mu sync.Mutex

	phase       circuitPhase
	probe       *probeBatch // 結果待ちの試行。無ければ nil
	failures    int
	threshold   int // 0 以下でサーキット無効
	openCount   int
	curCooldown time.Duration
	backoff     backoff.Exponential
}

// newCircuit は、サーキットブレーカを生成します。threshold が 0 以下なら常に Closed のままです。
func newCircuit(threshold int, bo backoff.Exponential) *circuit {
	return &circuit{threshold: threshold, backoff: bo}
}

// phaseNow は、現在の状態を返します。
func (c *circuit) phaseNow() circuitPhase {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.phase
}

// cooldown は、現在の Open エピソードの cooldown を返します。
func (c *circuit) cooldown() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curCooldown
}

// toHalfOpen は、Open から Half-open へ遷移します（cooldown の経過は確かめません）。
func (c *circuit) toHalfOpen() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phase == phaseOpen {
		c.phase = phaseHalfOpen
	}
}

// beginProbe は、Half-open で結果待ちの試行が無ければ、新しい試行を始めて返します。それ以外は nil を返します。
func (c *circuit) beginProbe() *probeBatch {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phase != phaseHalfOpen || c.probe != nil {
		return nil
	}
	c.probe = &probeBatch{}
	return c.probe
}

// probeReceived は、試行 p で届いた件数 n を記録します。n が 0 なら試行を取り消し、次の試行を始められるようにします。
func (c *circuit) probeReceived(p *probeBatch, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p == nil || c.probe != p {
		return
	}
	if n == 0 {
		c.probe = nil
		return
	}
	p.remaining = n
}

// onSuccess は、処理成功、または Permanent の退避成功・ブローカーへの委任を記録します。p はメッセージが属する試行で、通常の受信なら nil です。
// 結果待ちの試行の全件が成功すると Closed へ復帰します。
func (c *circuit) onSuccess(p *probeBatch) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p == nil {
		if c.phase == phaseClosed {
			c.failures = 0
		}
		return
	}
	if c.probe != p {
		return
	}
	p.remaining--
	if p.remaining > 0 {
		return
	}
	c.phase = phaseClosed
	c.probe = nil
	c.failures = 0
	c.openCount = 0
}

// onFailure は、Retryable 失敗または退避の失敗を記録します。p はメッセージが属する試行で、通常の受信なら nil です。
// Closed で連続失敗が閾値に達するか、結果待ちの試行が 1 件でも失敗すると Open へ遷移します。
func (c *circuit) onFailure(p *probeBatch) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p == nil {
		c.countFailure()
		return
	}
	if c.probe == p {
		c.trip()
	}
}

// onPollFailure は、Receive の失敗を記録します。Half-open なら Open へ遷移し、Closed なら連続失敗に数えます。
func (c *circuit) onPollFailure() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phase == phaseHalfOpen {
		c.trip()
		return
	}
	c.countFailure()
}

// countFailure は、Closed での連続失敗を数え、閾値に達したら Open へ遷移します（mu ロック下で呼ぶこと）。
func (c *circuit) countFailure() {
	if c.threshold <= 0 || c.phase != phaseClosed {
		return
	}
	c.failures++
	if c.failures >= c.threshold {
		c.trip()
	}
}

// trip は、Open へ遷移し cooldown を確定します（mu ロック下で呼ぶこと）。
func (c *circuit) trip() {
	c.phase = phaseOpen
	c.probe = nil
	c.curCooldown = c.backoff.Duration(c.openCount)
	c.openCount++
}

package jwt

import (
	"context"
	"crypto"
	"sync"
	"time"

	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/pkg/xerrors"
)

const (
	// defaultJWKSCacheTTL は、取得した JWKS を再取得するまでの既定の保持期間です（config 既定 AUTH_JWKS_CACHE_TTL と同値）。
	defaultJWKSCacheTTL = 1 * time.Hour
	// jwksRefreshCooldown は、cache miss（未知 kid / 期限切れ / 取得失敗）時の再取得の最小間隔です（config 既定 AUTH_JWKS_UNKNOWN_KID_COOLDOWN と同値）。
	// 未知 kid の連打抑止に加え、取得失敗後のリトライ間隔も兼ねます（DoS 抑止）。
	jwksRefreshCooldown = 60 * time.Second
)

var (
	// errJWKSKIDKnownAbsent は、現世代の JWKS で不在が確定済みの kid を要求された場合のエラーです。
	errJWKSKIDKnownAbsent = xerrors.New("jwks: kid known-absent in current key set")
	// errJWKSNoMatchingKID は、取得した JWKS に kid に対応する鍵が無い場合のエラーです。
	errJWKSNoMatchingKID = xerrors.New("jwks: no matching key for kid")
)

// jwksResolver は、JWKS エンドポイントから kid で公開鍵を解決する KeyResolver 実装です。
// 取得は httpclient に委ね、取得した JWK Set を TTL でキャッシュします。期限切れ・未知 kid のときに再取得します（遅延取得）。
type jwksResolver struct {
	client      httpclient.Client
	tracer      observability.LayerTracer
	urlFn       func(context.Context) (string, error)
	cacheTTL    time.Duration
	cooldown    time.Duration
	allowedAlgs []string
	clk         clock.Clock

	// fetchSem は取得を直列化し、同時に高々 1 回だけ HTTP させます（stampede 防止）。
	// 送信で獲得し受信で解放します。獲得を待つ側が自分の ctx で離脱できるよう、mutex ではなくチャネルで持ちます。
	fetchSem chan struct{}

	// inFlight は切り離して走っている取得の本数です（停止時の待ち合わせに使います）。
	inFlight sync.WaitGroup

	// mu は keys / fetchedAt / lastAttempt / lastErr / negative を保護します（取得の HTTP I/O 中は保持しません）。
	mu          sync.RWMutex
	keys        map[string]crypto.PublicKey
	fetchedAt   time.Time
	lastAttempt time.Time
	lastErr     error

	// negative は「取得済みの現世代で不在が確定した kid」の集合です（不在 kid の再取得連打を抑止）。
	// 現世代（fetchedAt から cacheTTL 以内）でのみ有効で、公開鍵集合が変わる取得成功でクリアします。
	// これにより、回転で新規追加された kid は negative に載らないため次の取得で解決でき、確定的に不在な kid の再問い合わせだけを抑えます。
	negative map[string]struct{}
}

// newJWKSResolver は、JWKS 解決器を生成します（この時点では取得しません＝遅延取得）。
// cacheTTL / cooldown が非正、allowedAlgs が空のときは、それぞれ既定値へフォールバックします。
func newJWKSResolver(
	client httpclient.Client,
	urlFn func(context.Context) (string, error),
	cacheTTL time.Duration,
	allowedAlgs []string,
	cooldown time.Duration,
	clk clock.Clock,
	tf observability.TracerFactory,
) *jwksResolver {
	if tf == nil {
		tf = observability.NewDisabledTracerFactory()
	}
	if cacheTTL <= 0 {
		cacheTTL = defaultJWKSCacheTTL
	}
	if cooldown <= 0 {
		cooldown = jwksRefreshCooldown
	}
	if len(allowedAlgs) == 0 {
		allowedAlgs = defaultAllowedAlgs
	}
	return &jwksResolver{
		client:      client,
		tracer:      tf.Infra(),
		urlFn:       urlFn,
		cacheTTL:    cacheTTL,
		cooldown:    cooldown,
		allowedAlgs: allowedAlgs,
		clk:         clk,
		fetchSem:    make(chan struct{}, 1),
		keys:        map[string]crypto.PublicKey{},
	}
}

// ResolveKey は、kid に対応する署名検証用公開鍵を返します（KeyResolver 実装）。
// 鮮度内のキャッシュで解決できない場合は JWKS を再取得します。
// ただし、鮮度内に不在が確定した kid は再取得せずに拒否し、cooldown 中は再取得しません。
func (r *jwksResolver) ResolveKey(ctx context.Context, kid string) (crypto.PublicKey, error) {
	if key := r.lookup(kid); key != nil {
		return key, nil
	}
	// 現世代で不在が確定済みの kid は再取得せず即座に拒否する（再取得連打の抑止）。
	if r.negativelyCached(kid) {
		return nil, errJWKSKIDKnownAbsent
	}
	fetched, err := r.refresh(ctx)
	if err != nil {
		return nil, err
	}
	if key := r.lookup(kid); key != nil {
		return key, nil
	}
	// 実際に取得した世代でのみ不在を確定する。cooldown で未取得（throttle）のときに記録すると、
	// その後 cooldown が明けても cacheTTL 満了まで再取得がブロックされ、回転追加の kid を取りこぼす。
	if fetched {
		r.recordAbsent(kid)
	}
	return nil, errJWKSNoMatchingKID
}

// negativelyCached は、現世代（鮮度内）で kid が不在確定として記録済みかを返します。
// キャッシュが空 / 期限切れのとき、および kid が negative に未記録のときも false を返します。
// false は「再取得で解決を試みるべき」を意味し、kid の存在は保証しません。
func (r *jwksResolver) negativelyCached(kid string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.fetchedAt.IsZero() || r.clk.Now().Sub(r.fetchedAt) >= r.cacheTTL {
		return false
	}
	_, ok := r.negative[kid]
	return ok
}

// recordAbsent は、現世代で不在が確定した kid を negative へ記録します。
// 鮮度外（fetchedAt ゼロ / cacheTTL 以上経過）では記録しません。
func (r *jwksResolver) recordAbsent(kid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fetchedAt.IsZero() || r.clk.Now().Sub(r.fetchedAt) >= r.cacheTTL {
		return
	}
	if r.negative == nil {
		r.negative = map[string]struct{}{}
	}
	r.negative[kid] = struct{}{}
}

// lookup は、鮮度内のキャッシュから kid に対応する鍵を返します（無ければ nil）。
func (r *jwksResolver) lookup(kid string) crypto.PublicKey {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.fetchedAt.IsZero() || r.clk.Now().Sub(r.fetchedAt) >= r.cacheTTL {
		return nil
	}
	return r.keys[kid]
}

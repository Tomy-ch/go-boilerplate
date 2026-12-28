package httpclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"go-boilerplate/internal/apperror"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/pkg/xerrors"
)

// idempotencyHeader は、冪等性キーを伝搬する HTTP ヘッダ名です。
const idempotencyHeader = "Idempotency-Key"

const asciiDEL = 0x7f

// client は、Client の実装です。
type client struct {
	httpClient *http.Client
	sleeper    clock.Sleeper
	clk        clock.Clock
	registry   Registry
	metrics    *otelmetrics.HTTPClientMetrics
	budget     *retryBudget
	breakers   *breakerManager
}

// retryDeadline は、次の試行を始めてよい期限です。
type retryDeadline struct {
	// overall は、注入 clock 基準の overall デッドラインです。
	overall time.Time
	// caller は、呼び出し元の ctx の期限（実時刻）です。期限が無ければゼロ値です。
	caller time.Time
}

// New は、resilient な外部 HTTP 通信の substrate を生成します。
// transport は observability が計装した不透明な outbound transport で、公開 API に net/http 型を露出しません。
func New(
	transport *otelhttpclient.HTTPClientTransport,
	sleeper clock.Sleeper,
	clk clock.Clock,
	registry Registry,
	metrics *otelmetrics.HTTPClientMetrics,
) Client {
	return &client{
		httpClient: &http.Client{
			Transport:     transport.RoundTripper(),
			CheckRedirect: noFollowRedirect,
		},
		sleeper:  sleeper,
		clk:      clk,
		registry: registry,
		metrics:  metrics,
		budget:   newRetryBudget(),
		breakers: newBreakerManager(),
	}
}

// noFollowRedirect は、リダイレクトを追従せず最終レスポンス（3xx）をそのまま返します。
// 追従先の検証を呼び出し側に委ね、未検証ホストへの自動接続（SSRF 面）を避けます。
func noFollowRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// validate は、型で防げない Request の precondition を検査します。
// 空 Downstream / ゼロ値 Method / AllowRetry の空 key / ヘッダ値にできない key はいずれも ErrInvalidArgument で弾きます。
func (r *Request) validate() error {
	switch {
	case r.downstream == "":
		return errDownstreamRequired
	case r.method == (Method{}):
		return errMethodRequired
	case r.allowRetry && r.idempotencyKey == "":
		return errIdempotencyKeyRequired
	case r.idempotencyKey != "" && !isValidIdempotencyKey(r.idempotencyKey):
		return errIdempotencyKeyInvalid
	}
	return nil
}

func isValidIdempotencyKey(key string) bool {
	if key == "" || strings.TrimSpace(key) != key {
		return false
	}
	for _, c := range []byte(key) {
		if (c < ' ' && c != '\t') || c == asciiDEL {
			return false
		}
	}
	return true
}

// Do は、req を送信し Response を返します。retry / backoff / deadline 規律を含みます。
func (c *client) Do(ctx context.Context, req *Request) (*Response, error) {
	if err := req.validate(); err != nil {
		return nil, err
	}

	profile := c.registry.Profile(req.downstream)
	if profile.fixedURL != "" && req.url != profile.fixedURL {
		return nil, xerrors.Wrap(apperror.ErrInvalidArgument, "request does not match the configured downstream endpoint")
	}
	ds := string(req.downstream)

	callerDeadline, _ := ctx.Deadline()

	// overall I/O デッドラインは実時間で設定する。context のタイマーは実時刻基準のため、
	// 注入 clock を絶対期限に使うと実時刻とのズレで期限が意図せずずれる。
	ctx, cancel := context.WithTimeoutCause(ctx, profile.OverallTimeout, errClientTimeout)
	defer cancel()
	// retry 可否は注入 clock のタイムライン上で決定的に判定するため、期限を注入 clock 基準でも保持する。
	deadline := retryDeadline{overall: c.clk.Now().Add(profile.OverallTimeout), caller: callerDeadline}

	c.metrics.InFlightAdd(ctx, ds, 1)
	defer c.metrics.InFlightAdd(ctx, ds, -1)
	c.budget.refill(req.downstream, profile.RetryBudgetRatio)

	start := c.clk.Now()
	resp, err := c.doWithRetry(ctx, req, profile, ds, deadline)
	c.metrics.RecordLatencyMs(ctx, ds, float64(c.clk.Now().Sub(start).Milliseconds()))

	c.recordOutcome(ctx, ds, resp, err)
	return resp, err
}

// RecordInvalidResponse は、呼び出し側が使えなかった応答を、理由 invalid_response の失敗として計上します。
func (c *client) RecordInvalidResponse(ctx context.Context, downstream Downstream) {
	c.metrics.RecordError(ctx, string(downstream), "invalid_response")
}

// doWithRetry は、breaker / budget / backoff を伴う retry ループを回します。
func (c *client) doWithRetry(ctx context.Context, req *Request, profile Profile, ds string, deadline retryDeadline) (*Response, error) {
	retrySafe := isRetrySafe(req)
	br := c.breakers.get(req.downstream, profile.Breaker)

	// breaker 状態は level（gauge）なので、最終状態を呼び出し終了時に 1 回だけ記録する。
	defer func() { c.metrics.SetBreakerState(ctx, ds, int64(br.currentState())) }()

	// MaxAttempts が未設定/不正でも最低 1 回は試行し、(nil, nil) を返さないようにする。
	maxAttempts := max(1, profile.MaxAttempts)

	var resp *Response
	var err error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		allowed, generation := br.allow(c.clk.Now())
		if !allowed {
			return c.stopByBreaker(req.downstream, attempt, resp, err)
		}

		if attempt > 1 {
			c.metrics.RecordRetry(ctx, ds)
		}

		var outcome attemptOutcome
		resp, outcome, err = c.attempt(ctx, req, profile)
		br.record(outcome, c.clk.Now(), generation)

		if !retrySafe || !RetryableOutcome(resp, err) || attempt == maxAttempts {
			return resp, err
		}

		wait := retryWait(attempt, profile, resp, c.clk.Now())
		if !c.canRetryWithin(deadline, wait) || !c.budget.tryConsume(req.downstream) {
			return resp, err
		}
		if serr := c.sleepBeforeRetry(ctx, wait); serr != nil {
			c.budget.refund(req.downstream)
			return nil, normalizeTransportError(serr)
		}
	}
	return resp, err
}

// stopByBreaker は、attempt 回目が breaker に拒否されたときの結果を返します。
// 直前の試行で応答を得ていれば、その応答とエラーを返します。
func (c *client) stopByBreaker(d Downstream, attempt int, resp *Response, err error) (*Response, error) {
	if attempt > 1 {
		c.budget.refund(d)
	}
	if resp == nil {
		return nil, xerrors.Wrap(errCircuitOpen, string(d))
	}
	return resp, err
}

// canRetryWithin は、backoff 待機後に期限より前に次の試行を開始できるかを判定します。
func (c *client) canRetryWithin(deadline retryDeadline, backoff time.Duration) bool {
	if !c.clk.Now().Add(backoff).Before(deadline.overall) {
		return false
	}
	return deadline.caller.IsZero() || backoff < time.Until(deadline.caller)
}

func (c *client) sleepBeforeRetry(ctx context.Context, wait time.Duration) error {
	if err := c.sleeper.Sleep(ctx, wait); err != nil {
		return err
	}
	return ctx.Err()
}

// recordOutcome は、呼び出し結果を metrics に計上します。
func (c *client) recordOutcome(ctx context.Context, ds string, resp *Response, err error) {
	var class string
	if resp != nil {
		class = statusClass(resp.StatusCode)
		c.metrics.RecordRequest(ctx, ds, class)
	}
	if err == nil {
		return
	}

	switch {
	case resp != nil:
		c.metrics.RecordError(ctx, ds, "http_"+class)
	case xerrors.Is(err, errCircuitOpen):
		c.metrics.RecordError(ctx, ds, "circuit_open")
	case xerrors.Is(err, apperror.ErrCanceled):
		c.metrics.RecordError(ctx, ds, "canceled")
	default:
		c.metrics.RecordError(ctx, ds, "transport")
	}
}

// buildRequest は、自前型の Request から net/http のリクエストを組み立てます。
func buildRequest(ctx context.Context, req *Request) (*http.Request, error) {
	var body io.Reader
	if len(req.body) > 0 {
		body = bytes.NewReader(req.body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.method.String(), req.url, body)
	if err != nil {
		return nil, err
	}

	for key, values := range req.header {
		for _, v := range values {
			httpReq.Header.Add(key, v)
		}
	}
	if req.idempotencyKey != "" {
		httpReq.Header.Set(idempotencyHeader, req.idempotencyKey)
	}
	return httpReq, nil
}

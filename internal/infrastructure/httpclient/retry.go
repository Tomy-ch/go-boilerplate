package httpclient

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/backoff"
	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"
)

// retryableStatusTooManyRequests / retryableStatusServerErrorMin は、retry 対象のステータス境界です。
const (
	retryableStatusTooManyRequests = 429
	retryableStatusServerErrorMin  = 500
	// backoffMultiplier は、指数バックオフの attempt ごとの倍率です。
	backoffMultiplier = 2
	// retryAfterHeader は、サーバが推奨する再試行待機時間を伝える HTTP ヘッダ名です。
	retryAfterHeader = "Retry-After"
)

// isRetrySafe は、req が retry してよいリクエストかを返します。
// 冪等メソッド(GET/PUT/DELETE)は常に安全、非冪等メソッド(POST/PATCH)は AllowRetry 明示時のみ安全です。
func isRetrySafe(req *Request) bool {
	switch req.method {
	case MethodGet(), MethodPut(), MethodDelete():
		return true
	case MethodPost(), MethodPatch():
		return req.allowRetry
	default:
		return false
	}
}

// RetryableOutcome は、試行結果が retry 対象かを返します。
// 5xx / 429 / 応答未取得の transport 失敗は retry 対象、それ以外（成功、429 を除く 4xx、3xx、応答の上限超過、
// ctx cancel、接続先の拒否）は対象外です。
// この判定表を持つのはこの関数だけです（公開理由は README の Design Policy を参照）。
func RetryableOutcome(resp *Response, err error) bool {
	if err == nil {
		return false
	}
	if xerrors.Is(err, apperror.ErrCanceled) {
		return false
	}
	if resp != nil {
		return resp.StatusCode == retryableStatusTooManyRequests ||
			resp.StatusCode >= retryableStatusServerErrorMin
	}
	// レスポンス上限超過と接続先の拒否は ErrUnavailable(503) だが、同じ呼び出しの中では試し直さないので明示除外する
	// （HTTP ステータス写像は 503 のまま保ち、retry 可否だけをここで分離する）。
	if xerrors.Is(err, errResponseTooLarge) || xerrors.Is(err, ErrDestinationBlocked) {
		return false
	}
	// 応答未取得は transport 失敗(ErrUnavailable)のみ retry 対象。
	// buildRequest 由来の client エラー(ErrInvalidArgument 等)は決定的なので retry しない。
	return xerrors.Is(err, apperror.ErrUnavailable)
}

// computeBackoff は、attempt（1 起算）に対する指数バックオフ + full jitter の待機時間を返します。
func computeBackoff(attempt int, profile Profile) time.Duration {
	if attempt < 1 {
		attempt = 1
	}

	exp := backoff.Exponential{
		Initial:    profile.BaseBackoff,
		Max:        profile.MaxBackoff,
		Multiplier: backoffMultiplier,
	}
	return retry.Full(exp.Duration(attempt - 1))
}

// retryWait は、次の retry までの待機時間を決定します。
// レスポンスに Retry-After があればそれを優先し、無ければ指数バックオフ + full jitter を用います。
// Retry-After が過大でも overall deadline 規律（canRetryWithin）が別途打ち切るため、ここでは上限を設けません。
func retryWait(attempt int, profile Profile, resp *Response, now time.Time) time.Duration {
	if resp != nil {
		if d, ok := resp.RetryAfter(now); ok {
			return d
		}
	}
	return computeBackoff(attempt, profile)
}

// RetryAfter は、上流が指定した有効な待機時間を返します。
func (r *Response) RetryAfter(now time.Time) (time.Duration, bool) {
	if r == nil {
		return 0, false
	}
	return retryAfter(r.Header, now)
}

// retryAfter は、Retry-After ヘッダ（delay-seconds 形式 / HTTP-date 形式）を解釈し待機時間を返します。
// 解釈できない / 不在の場合は (0, false) を返し、呼び出し側は通常のバックオフへ fallback します。
func retryAfter(header Header, now time.Time) (time.Duration, bool) {
	if header == nil {
		return 0, false
	}
	values, ok := header[retryAfterHeader]
	if !ok || len(values) == 0 {
		return 0, false
	}

	raw := strings.TrimSpace(values[0])
	if raw == "" {
		return 0, false
	}

	// delay-seconds 形式（非負整数秒）。
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs < 0 || int64(secs) > int64((1<<63-1)/time.Second) {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}

	// HTTP-date 形式。
	if at, err := http.ParseTime(raw); err == nil {
		return max(0, at.Sub(now)), true
	}
	return 0, false
}

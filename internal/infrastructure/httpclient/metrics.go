package httpclient

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"
)

// RecordInvalidResponse は、呼び出し側が使えなかった応答を、理由 invalid_response の失敗として計上します。
func (c *client) RecordInvalidResponse(ctx context.Context, downstream Downstream) {
	c.metrics.RecordError(ctx, string(downstream), "invalid_response")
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

package httpclient

import (
	"context"
	"fmt"
	"io"

	"go-boilerplate/internal/apperror"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/pkg/xerrors"
)

// attempt は、1 回の HTTP 試行を行います。
func (c *client) attempt(ctx context.Context, req *Request, profile Profile) (*Response, attemptOutcome, error) {
	attemptCtx, cancel := context.WithTimeoutCause(ctx, profile.PerAttemptTimeout, errClientTimeout)
	defer cancel()
	attemptCtx = otelhttpclient.ContextWithTracePropagation(attemptCtx, profile.PropagateTrace)
	attemptCtx = otelhttpclient.ContextWithAllowPrivateNetwork(attemptCtx, profile.AllowPrivateNetwork)

	httpReq, err := buildRequest(attemptCtx, req)
	if err != nil {
		return nil, attemptIgnored, xerrors.Wrap(apperror.ErrInvalidArgument, redactErrMessage(err))
	}
	if profile.authority != "" {
		httpReq.Host = profile.authority
	}

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, unansweredOutcome(attemptCtx, err), normalizeTransportError(err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	if httpResp.StatusCode < statusSuccessMin {
		return nil, attemptFailed, xerrors.Wrap(
			apperror.ErrUnavailable, fmt.Sprintf("downstream %s returned an unexpected response", req.downstream),
		)
	}

	body, err := readBody(httpResp.Body, profile.MaxResponseBytes)
	if err != nil {
		// 上限超過は決定的失敗なのでそのまま返す（非 retry 化は RetryableOutcome が担う）。
		// それ以外は応答未完了の transport 失敗として正規化する（Do 失敗経路と一貫）。
		if xerrors.Is(err, errResponseTooLarge) {
			return nil, attemptSucceeded, err
		}
		return nil, unansweredOutcome(attemptCtx, err), normalizeTransportError(err)
	}

	resp := &Response{
		StatusCode: httpResp.StatusCode,
		Header:     Header(httpResp.Header),
		Body:       body,
	}

	if appErr := statusToAppError(httpResp.StatusCode); appErr != nil {
		msg := fmt.Sprintf("downstream %s returned status %d", req.downstream, httpResp.StatusCode)
		appErr = xerrors.Wrap(appErr, msg)
		if RetryableOutcome(resp, appErr) {
			return resp, attemptFailed, appErr
		}
		return resp, attemptSucceeded, appErr
	}
	return resp, attemptSucceeded, nil
}

func unansweredOutcome(ctx context.Context, err error) attemptOutcome {
	if otelhttpclient.IsDestinationBlocked(err) {
		return attemptIgnored
	}
	cause := context.Cause(ctx)
	if cause == nil || xerrors.Is(cause, errClientTimeout) {
		return attemptFailed
	}
	if xerrors.Is(err, ctx.Err()) || xerrors.Is(err, cause) {
		return attemptIgnored
	}
	return attemptFailed
}

// readBody は、レスポンスボディを maxBytes まで読み込みます。上限超過時はエラーを返します。
func readBody(body io.Reader, maxBytes int64) ([]byte, error) {
	limited := io.LimitReader(body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errResponseTooLarge
	}
	return data, nil
}

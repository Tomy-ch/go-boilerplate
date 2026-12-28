package httpclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
)

// idempotencyHeader は、冪等性キーを伝搬する HTTP ヘッダ名です。
const idempotencyHeader = "Idempotency-Key"

const asciiDEL = 0x7f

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

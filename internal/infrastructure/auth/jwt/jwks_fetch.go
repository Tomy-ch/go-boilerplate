package jwt

import (
	"context"
	"crypto"
	"crypto/rsa"
	"encoding/json"
	"slices"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/pkg/xerrors"
)

const (
	// jwksDownstream は、httpclient substrate の論理依存名です（profile / breaker / budget / metrics のキー）。
	jwksDownstream httpclient.Downstream = "jwks"
	// jwksOverallTimeout は、JWKS/discovery 取得の全体タイムアウトです（substrate 既定 10s から短縮）。
	// 認証は未知 kid 時に同期ブロックするホットパスのため、全体上限を短くする。
	jwksOverallTimeout = 5 * time.Second
	// jwksMaxAttempts は、JWKS/discovery 取得の最大試行回数です（初回 + retry）。
	jwksMaxAttempts = 2
	// jwksMaxResponseBytes は、読み込む JWKS/discovery 応答の上限バイト数です（substrate 既定 4 MiB から縮小）。
	// JWKS/discovery 文書は KB オーダーのため、メモリ DoS を抑制する。
	jwksMaxResponseBytes = 1 << 20 // 1 MiB
)

var (
	// errJWKSMalformed は、JWKS(JSON) の解釈に失敗した場合のエラーです。
	// 文書ごと使えない失敗は、どのトークンについても検証を遂行できないことを意味するため、
	// 特定 kid の不在（errJWKSKIDKnownAbsent / errJWKSNoMatchingKID）と違い利用不能として分類します。
	errJWKSMalformed = xerrors.Wrap(apperror.ErrUnavailable, "jwks: malformed key set")
	// errJWKSNoKeys は、JWKS に利用可能な鍵（kid 付き）が無い場合のエラーです。
	errJWKSNoKeys = xerrors.Wrap(apperror.ErrUnavailable, "jwks: no usable keys with kid")
	// errJWKSDuplicateKID は、JWKS に重複した kid が含まれる場合のエラーです（文書ごと不採用）。
	errJWKSDuplicateKID = xerrors.Wrap(apperror.ErrUnavailable, "jwks: duplicate kid")
)

// NewDownstreamProfile は、JWKS/discovery 取得向けの httpclient resilient プロファイルを返します。
// 外部 IdP へ内部相関 ID を漏らさないよう trace は伝搬しません。
// allowPrivateNetwork は private 網宛て接続の可否で、環境に応じた解決は DI が行います（infra は env を知らない）。
// 認証ホットパス向けに全体タイムアウト・試行回数・応答上限を substrate 既定より絞ります。
func NewDownstreamProfile(allowPrivateNetwork bool) httpclient.DownstreamProfile {
	p := httpclient.DefaultProfile()
	p.PropagateTrace = false
	p.AllowPrivateNetwork = allowPrivateNetwork
	p.OverallTimeout = jwksOverallTimeout
	p.MaxAttempts = jwksMaxAttempts
	p.MaxResponseBytes = jwksMaxResponseBytes
	return httpclient.DownstreamProfile{Name: jwksDownstream, Profile: p}
}

// RequiredDownstream は、JWKS 取得に用いる Downstream を返します。
// required_downstreams へ供給することで、対応する profile が未登録のときに起動が失敗します。
func RequiredDownstream() httpclient.Downstream {
	return jwksDownstream
}

// fetch は、httpclient substrate 経由で JWKS を取得し、kid→公開鍵のマップへ変換します。
// タイムアウト・キャンセルは ctx と substrate の profile が担います。
func (r *jwksResolver) fetch(ctx context.Context) (map[string]crypto.PublicKey, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	url, err := r.urlFn(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(ctx, httpclient.NewRequest(httpclient.MethodGet(), jwksDownstream, url))
	if err != nil {
		return nil, err
	}
	keys, err := parseJWKSKeys(resp.Body, r.allowedAlgs)
	if err != nil {
		r.client.RecordInvalidResponse(ctx, jwksDownstream)
		return nil, err
	}
	return keys, nil
}

// parseJWKSKeys は、JWKS(JSON) を kid→公開鍵のマップへパースします。
// kid 付きの RSA 公開鍵のうち、use が未指定か sig で、alg が未指定か allowedAlgs に含まれるものを採用します。
// 採用できる鍵が 1 件も無い場合と、採用する鍵の kid が重複する場合はエラーを返します。
func parseJWKSKeys(data []byte, allowedAlgs []string) (map[string]crypto.PublicKey, error) {
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, errJWKSMalformed
	}

	keys := make(map[string]crypto.PublicKey, len(set.Keys))
	for i := range set.Keys {
		k := set.Keys[i]
		// 署名用途以外（use=="enc" 等）は採用しない。use 未指定は RFC 7517 上 optional のため許容する。
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if k.Algorithm != "" && !slices.Contains(allowedAlgs, k.Algorithm) {
			continue
		}
		pub, ok := k.Key.(*rsa.PublicKey)
		if k.KeyID == "" || !ok {
			continue
		}
		// 重複 kid は silent な last-wins を避け、文書ごと不採用にする（攻撃・設定事故の兆候として loud に失敗する）。
		if _, dup := keys[k.KeyID]; dup {
			return nil, errJWKSDuplicateKID
		}
		keys[k.KeyID] = pub
	}
	if len(keys) == 0 {
		return nil, errJWKSNoKeys
	}
	return keys, nil
}

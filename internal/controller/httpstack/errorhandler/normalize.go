package errorhandler

import (
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/pkg/xerrors"
)

const (
	lowerBoundHTTPStatus = 400
	upperBoundHTTPStatus = 600
)

// StatusOf は、err の正規化で決まる HTTP ステータスを返します。err は変更しません。
func StatusOf(err error) int {
	return resolveHTTPError(err).HTTPStatus
}

// normalizeHTTPError は、HTTPエラーを正規化し、エラーレスポンスを生成します。
// リクエストIDを付与し、エラーの詳細を含めます。
func normalizeHTTPError(
	err error,
	requestID string,
) *response.HTTPErrorResponse {
	res := resolveHTTPError(err)
	res.RequestId = requestID
	return res
}

// resolveHTTPError は、err に対応するエラーレスポンスを返します。err が HTTPErrorResponse なら同じ値を返すことがあります。
func resolveHTTPError(err error) *response.HTTPErrorResponse {
	var he *response.HTTPErrorResponse
	if xerrors.As(err, &he) {
		// ステータスがエラー域外(400〜599 外)の不正な HTTPErrorResponse は、Internal を真とみなして 500 系へ矯正する。
		if !isErrorStatus(he.HTTPStatus) {
			res := response.NewHTTPErrorFromAppError(he.Internal)
			if he.Details != nil {
				res.Details = he.Details
			}
			return res
		}
		return he
	}

	if res := normalizeEchoHTTPError(err); res != nil {
		return res
	}

	return response.NewHTTPErrorFromAppError(err)
}

// isErrorStatus は、HTTPステータスコードがエラー範囲（400〜599）にあるかをチェックします。
func isErrorStatus(
	s int,
) bool {
	return lowerBoundHTTPStatus <= s && s < upperBoundHTTPStatus
}

package awsclient

import (
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws/retry"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/pkg/xerrors"
)

const (
	// maxTokenLength は、相手が送ったコードや request ID を文に載せる長さの上限です。
	maxTokenLength = 128
	invalidToken   = "invalid"
	// identityPrefix は、資格情報を得られなかったときに SDK が付ける、文の先頭です。
	identityPrefix = "get identity: "
	// signingPrefix は、署名に失敗したときに SDK が付ける、文の先頭です。
	signingPrefix = "sign request: "
	// waitExceededText は、table の作成を待ち切れなかったときに SDK が返す、値を含まない文です。
	waitExceededText = "exceeded max wait time for TableExists waiter"
)

// SafeError は、AWS SDK のエラーの文を、決まった項目だけの文に替えたエラーを返します。
// errors.Is と errors.As の判定は、xerrors の規則で元のエラーに委ねます。err が nil なら nil を返します。
//
// 載せるのは、サービス、操作、HTTP の状態、エラーコード、request ID、失敗の段階、上限まで試した回数、送信の失敗の種類です。
// サービスが返した説明の文は載せません。
func SafeError(err error) error {
	if err == nil {
		return nil
	}
	return otelhttpclient.NewSafeError(operationText(err), err)
}

// SafeToken は、相手が送ったコードや request ID を、形が合うときだけそのまま返します。
func SafeToken(token string) string {
	if token == "" || len(token) > maxTokenLength {
		return invalidToken
	}
	for _, r := range token {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		if !isLetter && !isDigit && !strings.ContainsRune("-_.:", r) {
			return invalidToken
		}
	}
	return token
}

// operationText は、サービスと操作の名前に、失敗の項目を続けた文を返します。
// 操作の中の操作は、資格情報の取得の呼び出しです。
func operationText(err error) string {
	var op *smithy.OperationError
	if !xerrors.As(err, &op) || op.Err == nil {
		return failureText(err)
	}
	text := op.Service() + " " + op.Operation() + ": "
	var inner *smithy.OperationError
	if xerrors.As(op.Err, &inner) {
		var exhausted *retry.MaxAttemptsError
		if xerrors.As(op.Err, &exhausted) && xerrors.As(exhausted.Err, &inner) {
			text += attemptsText(exhausted) + ", "
		}
		return text + "credentials: " + operationText(inner)
	}
	return text + failureText(op.Err)
}

func failureText(err error) string {
	details := responseDetails(err)
	stage, cause := failureStage(err)
	if stage != "" {
		details = append(details, stage)
	}
	details = append(details, attemptDetails(err)...)
	if text, ok := causeText(cause); ok || !isAPIError(err) {
		details = append(details, text)
	}
	return strings.Join(details, ", ")
}

// attemptDetails は、上限まで試した回数を、操作と資格情報の取得に分けて返します。どちらも上限に達していなければ空です。
func attemptDetails(err error) []string {
	var details []string
	var exhausted *retry.MaxAttemptsError
	if !strings.HasPrefix(err.Error(), identityPrefix) {
		if !xerrors.As(err, &exhausted) || exhausted.Err == nil {
			return nil
		}
		details = append(details, attemptsText(exhausted))
		err = exhausted.Err
	}
	if strings.HasPrefix(err.Error(), identityPrefix) && xerrors.As(err, &exhausted) {
		details = append(details, "credentials "+attemptsText(exhausted))
	}
	return details
}

func attemptsText(exhausted *retry.MaxAttemptsError) string {
	return "attempts " + strconv.Itoa(exhausted.Attempt)
}

// responseDetails は、応答から分かる項目を返します。応答が無いときは空です。
func responseDetails(err error) []string {
	var details []string
	if status := statusCode(err); status != 0 {
		details = append(details, "http status "+strconv.Itoa(status))
	}
	var api smithy.APIError
	if xerrors.As(err, &api) {
		details = append(details, "code "+SafeToken(api.ErrorCode()))
	}
	var identified interface{ ServiceRequestID() string }
	if xerrors.As(err, &identified) && identified.ServiceRequestID() != "" {
		details = append(details, "request id "+SafeToken(identified.ServiceRequestID()))
	}
	return details
}

// statusCode は、応答の状態を返します。応答が無いときは 0 です。
// 送信に失敗したとき、SDK は状態が 0 の空の応答を付けます。コンテナの資格情報の取得先のエラーは、状態だけを持ちます。
func statusCode(err error) int {
	var response *smithyhttp.ResponseError
	if xerrors.As(err, &response) {
		if response.Response == nil || response.Response.Response == nil {
			return 0
		}
		return response.HTTPStatusCode()
	}
	var reporter interface{ HTTPStatusCode() int }
	if xerrors.As(err, &reporter) {
		return reporter.HTTPStatusCode()
	}
	return 0
}

// failureStage は、失敗した段階と、その段階が包んでいた原因を返します。分からなければ段階は空です。
func failureStage(err error) (string, error) {
	var (
		serialize   *smithy.SerializationError
		signing     *v4.SigningError
		send        *smithyhttp.RequestSendError
		deserialize *smithy.DeserializationError
		exhausted   *retry.MaxAttemptsError
	)
	last := err
	if xerrors.As(err, &exhausted) && exhausted.Err != nil {
		last = exhausted.Err
	}
	switch {
	case strings.HasPrefix(err.Error(), identityPrefix):
		return "credentials", err
	case strings.HasPrefix(last.Error(), identityPrefix):
		return "credentials", last
	case xerrors.As(err, &serialize) && serialize.Err != nil:
		return "request encoding", serialize.Err
	case xerrors.As(err, &signing) && signing.Err != nil:
		return "request signing", signing.Err
	case strings.HasPrefix(last.Error(), signingPrefix):
		return "request signing", last
	case xerrors.As(err, &send) && send.Err != nil:
		return "request sending", send.Err
	case xerrors.As(err, &deserialize) && deserialize.Err != nil:
		return "response decoding", deserialize.Err
	default:
		return "", last
	}
}

func causeText(err error) (string, bool) {
	if err.Error() == waitExceededText {
		return waitExceededText, true
	}
	return otelhttpclient.SafeTransportText(err)
}

func isAPIError(err error) bool {
	var api smithy.APIError
	return xerrors.As(err, &api)
}

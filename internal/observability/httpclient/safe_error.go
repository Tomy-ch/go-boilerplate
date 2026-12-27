package httpclient

import (
	"go-boilerplate/pkg/xerrors"

	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

// safeError は、外へ出してよい文だけを見せ、判定は元のエラーに委ねるエラーです。
//
// 元のエラーは Unwrap ではたどれません。Unwrap を足さないでください。
type safeError struct {
	text      string
	cause     error
	errorType string
}

// timeouter は、期限切れかを答えるエラーです。
type timeouter interface {
	Timeout() bool
}

// temporaryReporter は、一時的なものかを答えるエラーです。
type temporaryReporter interface {
	Temporary() bool
}

// safeTimeoutError は、元のエラーが Timeout だけを持つときの safeError です。
type safeTimeoutError struct {
	*safeError

	timeout timeouter
}

// safeTemporaryError は、元のエラーが Temporary だけを持つときの safeError です。
type safeTemporaryError struct {
	*safeError

	temporary temporaryReporter
}

// safeNetError は、元のエラーが Timeout と Temporary の両方を持つときの safeError です。
type safeNetError struct {
	*safeError

	timeout   timeouter
	temporary temporaryReporter
}

// safeTexter は、文を外へ出してよいエラーの印です。
type safeTexter interface {
	safeText() string
}

// NewSafeError は、文を text に替え、errors.Is と errors.As の判定は cause に委ねるエラーを返します。
// text には、相手が送った値や URL を入れないでください。cause が nil なら nil を返します。
func NewSafeError(text string, cause error) error {
	if cause == nil {
		return nil
	}
	safe := &safeError{text: text, cause: cause, errorType: semconv.ErrorType(cause).Value.AsString()}
	// *url.Error は原因そのもののメソッドだけを見る。包まれた内側のものまで持たせると、判定が変わる。
	timeout, hasTimeout := any(cause).(timeouter)
	temporary, hasTemporary := any(cause).(temporaryReporter)
	switch {
	case hasTimeout && hasTemporary:
		return &safeNetError{safeError: safe, timeout: timeout, temporary: temporary}
	case hasTimeout:
		return &safeTimeoutError{safeError: safe, timeout: timeout}
	case hasTemporary:
		return &safeTemporaryError{safeError: safe, temporary: temporary}
	default:
		return safe
	}
}

// Error は、外へ出してよい文を返します。
func (e *safeError) Error() string {
	return e.text
}

// Is は、元のエラーが target に当たるかを、xerrors.Is の規則で返します。
func (e *safeError) Is(target error) bool {
	return xerrors.Is(e.cause, target)
}

// As は、元のエラーから target の型の値を取り出します。
func (e *safeError) As(target any) bool {
	return xerrors.As(e.cause, target)
}

// ErrorType は、span の error.type に、元のエラーの型の名前を使わせます。
func (e *safeError) ErrorType() string {
	return e.errorType
}

// safeText は、外へ出してよい文を返します。
func (e *safeError) safeText() string {
	return e.text
}

// Timeout は、元のエラーが期限切れかを返します。
func (e *safeTimeoutError) Timeout() bool {
	return e.timeout.Timeout()
}

// Temporary は、元のエラーが一時的なものかを返します。
func (e *safeTemporaryError) Temporary() bool {
	return e.temporary.Temporary()
}

// Timeout は、元のエラーが期限切れかを返します。
func (e *safeNetError) Timeout() bool {
	return e.timeout.Timeout()
}

// Temporary は、元のエラーが一時的なものかを返します。
func (e *safeNetError) Temporary() bool {
	return e.temporary.Temporary()
}

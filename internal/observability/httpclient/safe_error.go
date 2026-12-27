package httpclient

import (
	"net/url"

	"go-boilerplate/pkg/xerrors"

	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

// safeError は、外へ出してよい文だけを見せ、判定は元のエラーに委ねるエラーです。
//
// Unwrap は持ちません。ログの詳細の欄は %+v で原因をたどるため、持たせると元の文が出ます。
type safeError struct {
	text      string
	cause     error
	errorType string
}

// safeTimeoutError は、元のエラーが期限切れか一時的なものを表すときの safeError です。
type safeTimeoutError struct {
	*safeError

	timeout   bool
	temporary bool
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
	// *url.Error は、原因そのものが持つ Timeout と Temporary だけを見る。
	probe := &url.Error{Err: cause}
	if timeout, temporary := probe.Timeout(), probe.Temporary(); timeout || temporary {
		return &safeTimeoutError{safeError: safe, timeout: timeout, temporary: temporary}
	}
	return safe
}

// Error は、外へ出してよい文を返します。
func (e *safeError) Error() string {
	return e.text
}

// Is は、元のエラーが target に当たるかを返します。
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
	return e.timeout
}

// Temporary は、元のエラーが一時的なものかを返します。
func (e *safeTimeoutError) Temporary() bool {
	return e.temporary
}

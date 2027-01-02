package recovery

import (
	"fmt"

	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"
)

// panicError は、文を [observability.PanicText] に替え、判定は元のエラーに委ねるエラーです。
//
// 元のエラーは Unwrap ではたどれません。Unwrap を足さないでください。
type panicError struct {
	cause error
}

// Error は、cause の文の代わりに [observability.PanicText] の文を返します。
func (e *panicError) Error() string {
	return observability.PanicText(e.cause)
}

// Is は、元のエラーが target に当たるかを返します。
func (e *panicError) Is(target error) bool {
	return xerrors.Is(e.cause, target)
}

// As は、元のエラーから target の型の値を取り出します。
func (e *panicError) As(target any) bool {
	return xerrors.As(e.cause, target)
}

// ErrorType は、span の error.type に、元のエラーの型の名前を使わせます。
func (e *panicError) ErrorType() string {
	return fmt.Sprintf("%T", e.cause)
}

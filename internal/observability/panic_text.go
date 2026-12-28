package observability

import (
	"fmt"
	"runtime"
)

// PanicText は、recover で受け取った値 rec を、ログと span に出す文にして返します。
// 文に使うのは rec の型の名前だけです。rec 自身が [runtime.Error] のときだけ、型の名前の代わりに rec の文を使います。
func PanicText(rec any) string {
	if err, ok := rec.(runtime.Error); ok {
		return fmt.Sprintf("panic: %v", err)
	}

	return fmt.Sprintf("panic: %T", rec)
}

package observability

import (
	"fmt"
	"runtime"
)

// PanicText は、recover で受け取った値 rec を、ログと span に出してよい文にします。
// rec の文は値を含み得るため、型の名前だけを使います。Go の実行時エラーだけは、文も使います。
func PanicText(rec any) string {
	switch v := rec.(type) {
	case runtime.Error:
		return "panic: " + v.Error()
	case error:
		return "panic: " + ErrorType(v)
	default:
		return fmt.Sprintf("panic: %T", v)
	}
}

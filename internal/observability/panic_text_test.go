package observability

import (
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
)

func recoverFrom(f func()) (rec any) {
	defer func() { rec = recover() }()
	f()

	return nil
}

func TestPanicText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーは、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "panic: *withstack.withStack", PanicText(xerrors.New("dummy-value")))
		})

		t.Run("エラーでない値は、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "panic: string", PanicText("dummy-value"))
			assert.Equal(t, "panic: struct { Name string }", PanicText(struct{ Name string }{Name: "dummy-value"}))
		})

		t.Run("Go の実行時エラーは、文を残す", func(t *testing.T) {
			t.Parallel()

			items, index := []int{1, 2, 3}, 5
			assert.Equal(t, "panic: runtime error: index out of range [5] with length 3",
				PanicText(recoverFrom(func() { _ = items[index] })))
		})

		t.Run("実行時エラーを包んだエラーは、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			var m map[string]int
			cause, ok := recoverFrom(func() { m["a"] = 1 }).(error)
			assert.True(t, ok)

			assert.Equal(t, "panic: *withstack.withStack", PanicText(xerrors.Wrap(cause, "dummy-value")))
		})
	})
}

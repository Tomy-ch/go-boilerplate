package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_formatFindings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルの見出しに、行番号と種別を添えて並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "  a.md\n    :3  [path-ref] 壊れています", formatFindings([]finding{{"a.md", 3, "path-ref", "壊れています"}}))
		})

		t.Run("渡した順によらず、ファイル名と行番号で並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "  a.md\n    :2  [x] 1\n    :9  [x] 2\n\n  b.md\n    :1  [x] 3", formatFindings([]finding{
				{"b.md", 1, "x", "3"},
				{"a.md", 9, "x", "2"},
				{"a.md", 2, "x", "1"},
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指摘が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, formatFindings(nil))
		})
	})
}

package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/validate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const license = "MIT License\n\nCopyright (c) 2026 Old Holder\n\nPermission is hereby granted...\n"

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func write(t *testing.T, root, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(root, licenseFile), []byte(content), 0o600))
}

func read(t *testing.T, root string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, licenseFile)) //nolint:gosec // テスト内で組み立てたパス
	require.NoError(t, err)

	return string(content)
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権利者と年を書き換え、結果を出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, license)

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"--holder", "Example Inc.", "--year", "2030"}, &stdout, io.Discard))
			assert.Contains(t, read(t, root), "Copyright (c) 2030 Example Inc.\n")
			assert.Equal(t, "置換完了: LICENSE\n- Copyright (c) 2030 Example Inc.\n", stdout.String())
		})

		t.Run("年を省くと今年になる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, license)

			before := time.Now().Year()

			require.NoError(t, run(root, []string{"--holder", "Example Inc."}, io.Discard, io.Discard))

			after := time.Now().Year()
			assert.Contains(t, []string{
				"MIT License\n\nCopyright (c) " + strconv.Itoa(before) + " Example Inc.\n\nPermission is hereby granted...\n",
				"MIT License\n\nCopyright (c) " + strconv.Itoa(after) + " Example Inc.\n\nPermission is hereby granted...\n",
			}, read(t, root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権利者が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), nil, io.Discard, io.Discard), errRequired)
		})

		t.Run("年の形をしていない値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--holder", "A", "--year", "26"}, io.Discard, io.Discard), validate.ErrYear)
		})

		t.Run("余分な引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--holder", "A", "B"}, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("LICENSE が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"--holder", "A"}, io.Discard, io.Discard), fs.ErrNotExist)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, license)

			require.ErrorIs(t, run(root, []string{"--holder", "A"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_replace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dry-run では書かずに、書く内容を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, license)

			report, err := replace(root, "Copyright (c) 2030 A", true)
			require.NoError(t, err)
			assert.Equal(t, "ドライラン: LICENSE\n- Copyright (c) 2030 A\n", report)
			assert.Equal(t, license, read(t, root))
		})

		t.Run("既に同じなら、変更が無いと返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, license)

			report, err := replace(root, "Copyright (c) 2026 Old Holder", false)
			require.NoError(t, err)
			assert.Equal(t, "既に最新のため変更はありません。\n", report)
		})

		t.Run("条文の中の表記は変えない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "The above Copyright (c) notice shall be included.\n\nCopyright (c) 2026 Old\n")

			_, err := replace(root, "Copyright (c) 2030 A", false)
			require.NoError(t, err)
			assert.Equal(t, "The above Copyright (c) notice shall be included.\n\nCopyright (c) 2030 A\n", read(t, root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("著作権表示が無ければ、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "Copyright © 2026 Old\n")

			_, err := replace(root, "Copyright (c) 2030 A", false)
			require.ErrorIs(t, err, errNoNotice)
			assert.Equal(t, "Copyright © 2026 Old\n", read(t, root))
		})
	})
}

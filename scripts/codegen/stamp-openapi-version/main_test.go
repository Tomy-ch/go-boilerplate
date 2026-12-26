package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

func writeSpec(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "openapi.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), mode))

	return path
}

func requireContent(t *testing.T, path, want string) {
	t.Helper()

	got, err := os.ReadFile(path) //nolint:gosec // テスト内で組み立てた一時パス
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の ref から版を書き込む", func(t *testing.T) {
			t.Parallel()

			path := writeSpec(t, "  version: 1.0.0\n", 0o600)

			var stdout bytes.Buffer
			require.NoError(t, run([]string{"release/v2.3.0"}, "release/v9.9.9", path, &stdout))
			assert.Equal(t, "info.version: 1.0.0 → 2.3.0\n", stdout.String())
			requireContent(t, path, "  version: 2.3.0\n")
		})

		t.Run("引数が無ければ、既定の ref を使う", func(t *testing.T) {
			t.Parallel()

			path := writeSpec(t, "  version: 1.0.0\n", 0o600)

			var stdout bytes.Buffer
			require.NoError(t, run(nil, "release/v2.3.0", path, &stdout))
			assert.Equal(t, "info.version: 1.0.0 → 2.3.0\n", stdout.String())
			requireContent(t, path, "  version: 2.3.0\n")
		})

		t.Run("版が同じなら変更なしと報告する", func(t *testing.T) {
			t.Parallel()

			path := writeSpec(t, "  version: 1.0.0\n", 0o600)

			var stdout bytes.Buffer
			require.NoError(t, run(nil, "release/v1.0.0", path, &stdout))
			assert.Equal(t, "info.version は既に 1.0.0（変更なし）\n", stdout.String())
			requireContent(t, path, "  version: 1.0.0\n")
		})

		t.Run("対象外の ref は、何も書かずに成功する", func(t *testing.T) {
			t.Parallel()

			path := writeSpec(t, "  version: 1.0.0\n", 0o600)

			var stdout bytes.Buffer
			require.NoError(t, run(nil, "feature/x", path, &stdout))
			assert.Equal(t, "ref 'feature/x' は release/vX.Y.Z 形式ではないため version stamp をスキップします\n", stdout.String())
			requireContent(t, path, "  version: 1.0.0\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("version 行が無ければ、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			path := writeSpec(t, "openapi: 3.1.0\n", 0o600)
			require.ErrorIs(t, run(nil, "release/v2.3.0", path, io.Discard), errVersionMissing)
			requireContent(t, path, "openapi: 3.1.0\n")
		})

		t.Run("spec が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "missing.yaml")
			require.ErrorIs(t, run(nil, "release/v2.3.0", path, io.Discard), fs.ErrNotExist)
		})

		t.Run("spec に書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root では権限による書き込みの失敗を起こせない")
			}

			path := writeSpec(t, "  version: 1.0.0\n", 0o400)
			require.ErrorIs(t, run(nil, "release/v2.3.0", path, io.Discard), fs.ErrPermission)
		})

		t.Run("結果を出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			path := writeSpec(t, "  version: 1.0.0\n", 0o600)
			require.ErrorIs(t, run(nil, "feature/x", path, failingWriter{}), errWrite)
		})
	})
}

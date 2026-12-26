package main

import (
	"bytes"
	"flag"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/setup/lib/cliargs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // テスト内で組み立てたパス
	require.NoError(t, err)

	return string(content)
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の全部を書き換え、件数を出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "go.mod", "module old-api\n")
			write(t, root, "cmd/main.go", "import \"old-api/a\"\nimport \"old-api/b\"\n")
			write(t, root, "docs/a.md", "old-api\n")

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"old-api", "example"}, &stdout, io.Discard))
			assert.Equal(t, "module example\n", read(t, root, "go.mod"))
			assert.Equal(t, "import \"example/a\"\nimport \"example/b\"\n", read(t, root, "cmd/main.go"))
			assert.Equal(t, "old-api\n", read(t, root, "docs/a.md"))
			assert.Equal(t, "置換完了: 2ファイル / 3箇所\n- cmd/main.go (2箇所)\n- go.mod (1箇所)\n", stdout.String())
		})

		t.Run("名前の後ろに置いた --dry-run でも書かない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "go.mod", "module old-api\n")

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"old-api", "example", "--dry-run"}, &stdout, io.Discard))
			assert.Equal(t, "module old-api\n", read(t, root, "go.mod"))
			assert.Equal(t, "Dry Run: 1ファイル / 1箇所\n- go.mod (1箇所)\n", stdout.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("--help では、対象の範囲を含む使い方を出す", func(t *testing.T) {
			t.Parallel()

			var stderr bytes.Buffer

			require.ErrorIs(t, run(t.TempDir(), []string{"--help"}, io.Discard, &stderr), flag.ErrHelp)
			assert.Contains(t, stderr.String(), usage)
			assert.Contains(t, stderr.String(), "-dry-run")
		})

		t.Run("名前が 2 つ無ければ拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"old-api"}, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("書き込めないファイルがあれば、何も書く前に失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			write(t, root, "scripts/setup/a.go", "import \"old-api/a\"\n")
			write(t, root, "scripts/setup/b.go", "import \"old-api/b\"\n")
			require.NoError(t, os.Chmod(filepath.Join(root, "scripts/setup/b.go"), 0o400))

			require.ErrorIs(t, run(root, []string{"old-api", "example"}, io.Discard, io.Discard), fs.ErrPermission)
			assert.Equal(t, "import \"old-api/a\"\n", read(t, root, "scripts/setup/a.go"))
		})

		t.Run("使えない名前を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"old-api", "a/b"}, io.Discard, io.Discard), errName)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"old-api", "example"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_checkNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単純な名前の組を通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkNames(names{from: "old-api", to: "example-api"}))
			require.NoError(t, checkNames(names{from: "old_api.v1", to: "example.api_v2"}))
			require.NoError(t, checkNames(names{from: "old-api", to: "_private"}))
			require.NoError(t, checkNames(names{from: "old-api", to: "api"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("モジュールのパスや、記号で始まる名前を拒む", func(t *testing.T) {
			t.Parallel()

			for _, name := range []string{"", "example.com/org/api", "example api", ".", "..", ".hidden", "-flag"} {
				require.ErrorIs(t, checkNames(names{from: "old-api", to: name}), errName, name)
				require.ErrorIs(t, checkNames(names{from: name, to: "example"}), errName, name)
			}
		})

		t.Run("どちらの名前が使えないかを伝える", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, checkNames(names{from: "a/b", to: "example"}), "旧モジュール名")
			require.ErrorContains(t, checkNames(names{from: "old-api", to: "a/b"}), "新モジュール名")
		})

		t.Run("同じ名前を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkNames(names{from: "old-api", to: "old-api"}), errSame)
		})

		t.Run("旧の名前を含む名前を、理由と例を添えて拒む", func(t *testing.T) {
			t.Parallel()

			for _, name := range []string{"my-old-api", "old-api-v2", "my-old-api-v2"} {
				err := checkNames(names{from: "old-api", to: name})
				require.ErrorIs(t, err, errOverlap)
				require.ErrorContains(t, err, name)
				require.ErrorContains(t, err, "example-api や my-service")
			}
		})
	})
}

func Test_replace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の記号を、そのままの文字として扱う", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.md", "x a.c y abc z\n")

			_, err := replace(root, names{from: "a.c", to: "NEW"}, false)
			require.NoError(t, err)
			assert.Equal(t, "x NEW y abc z\n", read(t, root, "a.md"))
		})

		t.Run("どこにも無ければ、見つからないと返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.md", "本文\n")

			report, err := replace(root, names{from: "old-api", to: "example"}, false)
			require.NoError(t, err)
			assert.Equal(t, "置換対象は見つかりませんでした。\n", report)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で書き込めなくても、この道具のビルドに要るものは元のまま残る", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			write(t, root, "go.mod", "module old-api\n")
			write(t, root, "scripts/setup/a.go", "import \"old-api/a\"\n")
			write(t, root, "vendored.go", "import \"old-api/a\"\n")
			require.NoError(t, os.Chmod(filepath.Join(root, "vendored.go"), 0o400))

			_, err := replace(root, names{from: "old-api", to: "example"}, false)
			require.ErrorIs(t, err, fs.ErrPermission)
			assert.Equal(t, "module old-api\n", read(t, root, "go.mod"))
			assert.Equal(t, "import \"old-api/a\"\n", read(t, root, "scripts/setup/a.go"))
		})

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := replace(filepath.Join(t.TempDir(), "absent"), names{from: "old-api", to: "example"}, false)
			require.Error(t, err)
		})
	})
}

func Test_buildOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのファイル、scripts、go.mod の順にする", func(t *testing.T) {
			t.Parallel()

			assert.Less(t, buildOrder("internal/a.go"), buildOrder("scripts/setup/a.go"))
			assert.Less(t, buildOrder("scripts/setup/a.go"), buildOrder("go.mod"))
		})
	})
}

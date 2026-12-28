package dbslot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// writeSlot は、root に .gobp-db-slot を書き出します。
func writeSlot(t *testing.T, root, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(root, ".gobp-db-slot"), []byte(content), filePerm))
}

func Test_readSlotFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("KEY=VALUE を読み取る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, "wt3_local", got["DB_NAME_LOCAL"])
			assert.Equal(t, "wt3_test", got["DB_NAME_TEST"])
			assert.Equal(t, "gobp-wt-3", got["SERVE_PROJECT"])
			assert.Equal(t, "2013", got["MOCK_AUTH_HOST_PORT"])
		})

		t.Run("値に含まれる = は最初の 1 つだけで分割する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "AUTH_ISSUER=http://localhost:2013/?a=b\n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, "http://localhost:2013/?a=b", got["AUTH_ISSUER"])
		})

		t.Run("= を含まない行は読み飛ばす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "# comment\n\nSLOT=3\n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Len(t, got, 1)
			assert.Equal(t, "3", got["SLOT"])
		})

		t.Run("ファイルが無ければ空の map を返し、スロット未取得として扱わせる", func(t *testing.T) {
			t.Parallel()

			got, err := readSlotFile(filepath.Join(t.TempDir(), ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Empty(t, got)
			assert.NotNil(t, got)
		})

		t.Run("make と同じく、= の前後の空白を値と名前に含めない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "DB_NAME_LOCAL = wt3_local\n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, map[string]string{"DB_NAME_LOCAL": "wt3_local"}, got)
		})

		t.Run("同じ名前が重なれば、後の行の値を使う", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\nDB_NAME_LOCAL=wt3_local\n SLOT = 4 \n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, map[string]string{"SLOT": "4", "DB_NAME_LOCAL": "wt3_local"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るのに読み取れなければ、スロット未取得とせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := readSlotFile(t.TempDir())

			require.ErrorContains(t, err, "failed to read .gobp-db-slot")
		})
	})
}

func Test_slotNumber(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SLOT の番号を返す", func(t *testing.T) {
			t.Parallel()

			n, ok := slotNumber(map[string]string{"SLOT": "3"})

			assert.True(t, ok)
			assert.Equal(t, 3, n)
		})

		t.Run("SLOT が無いか数値でなければ false を返す", func(t *testing.T) {
			t.Parallel()

			_, missing := slotNumber(map[string]string{})
			_, broken := slotNumber(map[string]string{"SLOT": "abc"})

			assert.False(t, missing)
			assert.False(t, broken)
		})
	})
}

func TestPool_removeSlotFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルを消し、既に無くてもエラーにしない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")

			require.NoError(t, pool.removeSlotFile())
			assert.NoFileExists(t, pool.slotFilePath())
			require.NoError(t, pool.removeSlotFile())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消せなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			require.NoError(t, os.MkdirAll(filepath.Join(pool.slotFilePath(), "child"), dirPerm))

			require.ErrorContains(t, pool.removeSlotFile(), "failed to delete .gobp-db-slot")
		})
	})
}

func TestPool_slotFileHasNoTrailingSpace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pool, admin, comp := newAcquirePool(t, root, "")
	comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)
	expectIdle(admin, comp, "1")
	expectSlotDBs(admin, "1")
	require.NoError(t, pool.Acquire(context.Background()))

	b, err := os.ReadFile(filepath.Join(root, ".gobp-db-slot")) //nolint:gosec // テスト内の固定パス
	require.NoError(t, err)
	for line := range strings.SplitSeq(strings.TrimRight(string(b), "\n"), "\n") {
		assert.Equal(t, line, strings.TrimSpace(line), "行に余分な空白がないこと")
	}
}

func TestPool_slotFilePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自 worktree ルート直下の .gobp-db-slot を指す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, "/w/self", "")

			assert.Equal(t, "/w/self/.gobp-db-slot", pool.slotFilePath())
		})
	})
}

func TestPool_recordedSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run(".gobp-db-slot の SLOT を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, ".gobp-db-slot"), []byte("SLOT=3\nDB_NAME_TEST=wt3_test\n"), 0o600))
			p, _, _ := newMockPool(t, root, "")

			slot, ok, err := p.recordedSlot()
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, 3, slot)
		})

		t.Run("番号だけで DB 名の無いファイルでも、その番号を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\n")
			p, _, _ := newMockPool(t, root, "")

			slot, ok, err := p.recordedSlot()
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, 3, slot)
		})

		t.Run(".gobp-db-slot が無ければ false", func(t *testing.T) {
			t.Parallel()

			p, _, _ := newMockPool(t, t.TempDir(), "")
			_, ok, err := p.recordedSlot()
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の無い空のファイルは、未取得とせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "")
			p, _, _ := newMockPool(t, root, "")

			_, _, err := p.recordedSlot()

			require.ErrorIs(t, err, errSlotFileBroken)
		})

		t.Run("番号が数値でなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=abc\n")
			p, _, _ := newMockPool(t, root, "")

			_, _, err := p.recordedSlot()

			require.ErrorIs(t, err, errSlotFileBroken)
		})

		t.Run("ファイルを読み取れなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, slotFileName), dirPerm))
			p, _, _ := newMockPool(t, root, "")

			_, _, err := p.recordedSlot()

			require.ErrorContains(t, err, "failed to read .gobp-db-slot")
		})
	})
}

func TestPool_writeSlotFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB 名とホスト公開ポートをスロット番号で相対化して書き出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newCapturingPool(t, root)

			require.NoError(t, pool.writeSlotFile(5))

			path := filepath.Join(root, ".gobp-db-slot")
			b, err := os.ReadFile(path) //nolint:gosec // テスト内の固定パス
			require.NoError(t, err)
			content := string(b)
			assert.Contains(t, content, "SLOT=5")
			assert.Contains(t, content, "DB_NAME_LOCAL=wt5_local")
			assert.Contains(t, content, "DB_NAME_TEST=wt5_test")
			assert.Contains(t, content, "API_HOST_PORT=8085")
			assert.Contains(t, content, "MOCK_AUTH_HOST_PORT=4005")
			assert.Contains(t, content, "DLV_HOST_PORT=2350")
			assert.Contains(t, content, "PPROF_HOST_PORT=6065")
			assert.Contains(t, content, "COMPOSE_PROJECT_NAME=gobp-shared")
			assert.Contains(t, content, "SERVE_PROJECT=gobp-wt-5")

			fi, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(filePerm), fi.Mode().Perm())
		})

		t.Run("更新は置き換えで行い、開いている読み手には古い内容を見せたままにする", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newCapturingPool(t, t.TempDir())
			require.NoError(t, pool.writeSlotFile(5))
			reader, err := os.Open(pool.slotFilePath())
			require.NoError(t, err)
			t.Cleanup(func() { _ = reader.Close() })
			before, err := os.Stat(pool.slotFilePath())
			require.NoError(t, err)

			require.NoError(t, pool.writeSlotFile(6))

			opened, err := reader.Stat()
			require.NoError(t, err)
			assert.True(t, os.SameFile(before, opened))
			after, err := os.Stat(pool.slotFilePath())
			require.NoError(t, err)
			assert.False(t, os.SameFile(before, after))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出力先ディレクトリが存在しない場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newCapturingPool(t, filepath.Join(t.TempDir(), "missing"))

			require.Error(t, pool.writeSlotFile(1))
		})
	})
}

func TestPool_printSlotFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットファイルの内容をそのまま標準出力へ書き出す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, out := newCapturingPool(t, root)
			require.NoError(t, pool.writeSlotFile(1))

			require.NoError(t, pool.printSlotFile())

			b, err := os.ReadFile(filepath.Join(root, ".gobp-db-slot")) //nolint:gosec // テスト内の固定パス
			require.NoError(t, err)
			assert.Equal(t, string(b), out.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットファイルが無い場合はエラーを返し何も出力しない", func(t *testing.T) {
			t.Parallel()

			pool, _, out := newCapturingPool(t, t.TempDir())

			require.Error(t, pool.printSlotFile())
			assert.Empty(t, out.String())
		})
	})
}

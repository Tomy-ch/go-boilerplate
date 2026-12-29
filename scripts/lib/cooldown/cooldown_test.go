package cooldown

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapeModulePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// 未エスケープの大文字は proxy が 404 を返し「存在しないバージョン」に化ける。
		t.Run("大文字を ! + 小文字へ変換する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "github.com/!burnt!sushi/toml", EscapeModulePath("github.com/BurntSushi/toml"))
		})

		t.Run("小文字だけのパスは変えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "golang.org/x/sys", EscapeModulePath("golang.org/x/sys"))
		})
	})
}

func TestWriteFenced(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しに件数を添えて本体を text フェンスで包む", func(t *testing.T) {
			t.Parallel()
			var b strings.Builder
			WriteFenced(&b, "cooldown 未達", []string{"- a", "- b"})
			assert.Equal(t, "## cooldown 未達 (2)\n\n```text\n- a\n- b\n```\n\n", b.String())
		})

		// 本体の中身は pull request が決めるため、フェンス長は本体の側から取る。
		t.Run("本体がフェンスを閉じられない長さで包む", func(t *testing.T) {
			t.Parallel()
			var b strings.Builder
			WriteFenced(&b, "見出し", []string{"``` を含む理由"})
			assert.Equal(t, "## 見出し (1)\n\n````text\n``` を含む理由\n````\n\n", b.String())
		})
	})
}

func TestAppendOutput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無ければ自分だけが読み書きできるファイルを作り、件数を key=value で書く", func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "out")
			require.NoError(t, AppendOutput(path, 2, 111, 1))

			body, err := os.ReadFile(path) //nolint:gosec // path は t.TempDir 配下
			require.NoError(t, err)
			assert.Equal(t, "findings=2\naudited=111\nblocking=1\n", string(body))

			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Zero(t, info.Mode().Perm()&0o177)
		})

		// 上書きすると同じジョブの先行ステップが書いた出力を消してしまう。
		t.Run("既にある内容へ追記する", func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "out")
			require.NoError(t, os.WriteFile(path, []byte("existing=1\n"), 0o600))
			require.NoError(t, AppendOutput(path, 0, 3, 0))

			body, err := os.ReadFile(path) //nolint:gosec // path は t.TempDir 配下
			require.NoError(t, err)
			assert.Equal(t, "existing=1\nfindings=0\naudited=3\nblocking=0\n", string(body))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開けないパスはどの出力に失敗したかを含むエラーにする", func(t *testing.T) {
			t.Parallel()
			err := AppendOutput(filepath.Join(t.TempDir(), "absent-dir", "out"), 1, 1, 1)
			require.ErrorIs(t, err, fs.ErrNotExist)
			require.ErrorContains(t, err, "open GITHUB_OUTPUT")
		})
	})
}

func Test_fenceFor(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("バッククォートを含まなければ CommonMark の下限 3 を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "```", fenceFor("普通の理由"))
		})

		// 値と同じ長さのフェンスを返すと、値の側がフェンスを閉じて Markdown を脱出できる。
		t.Run("3 連バッククォートを含む値には 4 連を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "````", fenceFor("``` を含む理由"))
		})

		t.Run("最長の連より 1 つ長い長さを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "``````", fenceFor("a `````"))
			assert.Equal(t, "`````", fenceFor("`` と ```` と `"))
		})

		t.Run("連が途切れれば長さは数え直す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "```", fenceFor("`a`b`c`"))
		})
	})
}

package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeMise は、版の宣言をリポジトリの直下の mise.toml から、実行ファイルを同じ直下から求められたときだけ答える mise。
const fakeMise = `#!/bin/sh
case "$1" in
  config) [ "$#:$*" = "5:config get --file $RTK_TEST_ROOT/mise.toml tools.github:rtk-ai/rtk.version" ] && printf '%s\n' '1.4.0' ;;
  which) [ "$#:$* $(pwd -P)" = "2:which rtk $RTK_TEST_ROOT" ] && printf '%s\n' "$RTK_TEST_MISE_BIN" ;;
  *) exit 1 ;;
esac
`

// rtkFixture は、偽の mise と rtk を置くフォルダのパス。
type rtkFixture struct {
	root      string
	tools     string
	hookTools string
}

// newRTKFixture は、宣言と同じ版の rtk を tools に置き、hookTools を空で作ります。
func newRTKFixture(t *testing.T) rtkFixture {
	t.Helper()

	root := physicalTempDir(t)
	f := rtkFixture{root: root, tools: filepath.Join(root, "tools"), hookTools: filepath.Join(root, "hook tools")}

	require.NoError(t, os.Mkdir(f.tools, 0o750))
	require.NoError(t, os.Mkdir(f.hookTools, 0o750))
	writeExecutable(t, filepath.Join(f.tools, "mise"), fakeMise)
	writeExecutable(t, f.rtk(), "#!/bin/sh\n[ \"$MISE_AUTO_INSTALL\" = false ] || exit 1\nprintf '%s\\n' 'rtk 1.4.0'\n")

	return f
}

// rtk は、宣言と同じ版の rtk のパスを返します。
func (f rtkFixture) rtk() string {
	return filepath.Join(f.tools, "rtk")
}

// diagnose は、binPath を PATH の先頭に置いて rtk-diagnose.sh を走らせます。
func (f rtkFixture) diagnose(t *testing.T, binPath string, args ...string) result {
	t.Helper()

	repository, err := filepath.EvalSymlinks(repositoryFile(t, "."))
	require.NoError(t, err)

	got, err := invocation{
		dir:  f.root,
		env:  []string{"PATH=" + binPath + ":/usr/bin:/bin", "RTK_TEST_MISE_BIN=" + f.rtk(), "RTK_TEST_ROOT=" + repository},
		name: "/bin/sh",
		args: append([]string{repositoryFile(t, "scripts/agent/rtk-diagnose.sh")}, args...),
	}.execute(t.Context())
	require.NoError(t, err)

	return got
}

// report は、診断が成功したことを確かめ、その報告を返します。
func (f rtkFixture) report(t *testing.T, binPath string, args ...string) string {
	t.Helper()

	got := f.diagnose(t, binPath, args...)
	require.Zero(t, got.code, got.stderr)

	return got.stdout
}

func TestRTKDiagnose(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("現在の PATH で版の一致を調べ、フック未使用として表示する", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			report := f.report(t, f.tools)

			assert.Contains(t, report, "リポジトリ固定版: 1.4.0")
			assert.Contains(t, report, "mise の解決結果: 1.4.0 ("+f.rtk()+"、一致)")
			assert.Contains(t, report, "ホームフック: 未使用として確認")
			assert.Contains(t, report, "現在の PATH: 1.4.0 ("+f.rtk()+"、一致)")
		})

		t.Run("指定されたフックの PATH が別の版を解決すると、不一致になる", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			stale := filepath.Join(f.hookTools, "rtk")
			writeExecutable(t, stale, "#!/bin/sh\nprintf '%s\\n' 'rtk 0.49.0'\n")

			assert.Contains(t, f.report(t, f.tools, "--hook-path", f.hookTools), "ホームフックの PATH: 0.49.0 ("+stale+"、不一致)")
		})

		t.Run("相対 PATH から選んだ mise を、リポジトリの起点でも使う", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)

			assert.Contains(t, f.report(t, "tools"), "mise の解決結果: 1.4.0 ("+f.rtk()+"、一致)")
		})

		t.Run("フックの PATH が空のディレクトリなら、未導入と判定する", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)

			assert.Contains(t, f.report(t, f.tools, "--hook-path", f.hookTools), "ホームフックの PATH: 未導入または解決できません")
		})

		t.Run("実効 PATH が不明な場合は、端末の PATH で代用しない", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			report := f.report(t, f.tools, "--hook-path-unknown")

			assert.Contains(t, report, "ホームフック: 実効 PATH 不明")
			assert.NotContains(t, report, "現在の PATH")
		})

		t.Run("フックが解決した実行ファイルから版を確認できなければ、不明とする", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			writeExecutable(t, filepath.Join(f.hookTools, "rtk"), "#!/bin/sh\nexit 1\n")

			assert.Contains(t, f.report(t, f.tools, "--hook-path", f.hookTools), "ホームフックの PATH: 実効版不明")
		})

		t.Run("0 で終わっても rtk の版の形でなければ、不明とする", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			writeExecutable(t, filepath.Join(f.hookTools, "rtk"), "#!/bin/sh\nprintf '%s\\n' '1.4.0'\n")

			assert.Contains(t, f.report(t, f.tools, "--hook-path", f.hookTools), "ホームフックの PATH: 実効版不明")
		})

		t.Run("mise も rtk も無ければ、固定版は不明、どちらも未導入とする", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			report := f.report(t, f.hookTools)

			assert.Contains(t, report, "リポジトリ固定版: 不明\n")
			assert.Contains(t, report, "mise の解決結果: 未導入または解決できません\n")
			assert.Contains(t, report, "現在の PATH: 未導入または解決できません\n")
		})

		t.Run("固定版を読めなければ、解決した版を比較不可とする", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			writeExecutable(t, filepath.Join(f.tools, "mise"), "#!/bin/sh\n[ \"$1\" = which ] && printf '%s\\n' \"$RTK_TEST_MISE_BIN\"\n")
			report := f.report(t, f.tools)

			assert.Contains(t, report, "リポジトリ固定版: 不明\n")
			assert.Contains(t, report, "mise の解決結果: 1.4.0 ("+f.rtk()+"、比較不可)")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない引数なら、使い方を出して 2 を返す", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			got := f.diagnose(t, f.tools, "--unknown")

			assert.Equal(t, 2, got.code)
			assert.Empty(t, got.stdout)
			assert.Contains(t, got.stderr, "使い方:")
		})

		t.Run("--hook-path に値が無ければ、使い方を出して 2 を返す", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			got := f.diagnose(t, f.tools, "--hook-path")

			assert.Equal(t, 2, got.code)
			assert.Contains(t, got.stderr, "使い方:")
		})

		t.Run("--hook-path の値が 2 つあれば、使い方を出して 2 を返す", func(t *testing.T) {
			t.Parallel()

			f := newRTKFixture(t)
			got := f.diagnose(t, f.tools, "--hook-path", f.hookTools, f.tools)

			assert.Equal(t, 2, got.code)
			assert.Contains(t, got.stderr, "使い方:")
		})
	})
}

package agent

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	quietLogDirectory = "logs with spaces"

	// quietMakefile は、RUN を出力して ready-<RUN> を置く。WAIT なら release-<RUN> が置かれるまで待ち、FAIL なら失敗する。
	quietMakefile = `AI_LOG_DIR := ` + quietLogDirectory + `
include quiet.mk test.mk
.PHONY: probe scripts-test
probe scripts-test:
	@printf '出力 %s\n' '$(RUN)'; printf '診断 %s\n' '$(RUN)' >&2
	@touch 'ready-$(RUN)'; while [ -n '$(WAIT)' ] && [ ! -f 'release-$(RUN)' ]; do sleep 0.02; done
	@exit $(if $(FAIL),7,0)
`
)

// quietFixture は、静音実行の定義だけを持つ Makefile の置き場所。
type quietFixture struct {
	dir string
}

// runLog は、失敗した実行が案内したログのパスと中身。
type runLog struct {
	path    string
	content string
}

// outcome は、裏で走らせたコマンドの結果。
type outcome struct {
	result result
	err    error
}

func newQuietFixture(t *testing.T) quietFixture {
	t.Helper()

	f := quietFixture{dir: physicalTempDir(t)}

	writeText(t, f.path("quiet.mk"), readText(t, repositoryFile(t, ".makefiles/agents/quiet.mk")))
	writeText(t, f.path("test.mk"), readText(t, repositoryFile(t, ".makefiles/go/test.mk")))
	writeText(t, f.path("Makefile"), quietMakefile)

	return f
}

func readText(t *testing.T, path string) string {
	t.Helper()

	content, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	require.NoError(t, err)

	return string(content)
}

func (f quietFixture) path(names ...string) string {
	return filepath.Join(append([]string{f.dir}, names...)...)
}

// latest は、probe の最後の実行を指す固定パスを返します。
func (f quietFixture) latest() string {
	return f.path(quietLogDirectory, "probe.txt")
}

func (f quietFixture) command(stdin, name string, args ...string) invocation {
	return invocation{dir: f.dir, env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.dir}, stdin: stdin, name: name, args: args}
}

func (f quietFixture) runMake(t *testing.T, args ...string) result {
	t.Helper()

	got, err := f.command("", "make", append([]string{"--no-print-directory"}, args...)...).execute(t.Context())
	require.NoError(t, err)

	return got
}

// wrapper は、Codex のラッパーから ai-scripts-test を走らせます。
func (f quietFixture) wrapper(t *testing.T) result {
	t.Helper()

	got, err := f.command("", "sh", repositoryFile(t, ".codex/scripts/make-ai.sh"), "ai-scripts-test").execute(t.Context())
	require.NoError(t, err)

	return got
}

// start は、名前を RUN に渡した失敗する ai-probe を裏で走らせ、止めた所まで進むのを待ちます。
func (f quietFixture) start(t *testing.T, name string) <-chan outcome {
	t.Helper()

	done := make(chan outcome, 1)

	go func() {
		got, err := f.command("", "make", "--no-print-directory", "ai-probe", "RUN="+name, "WAIT=1", "FAIL=1").execute(t.Context())
		done <- outcome{result: got, err: err}

		close(done)
	}()

	// t.Context が終わるとコマンドが止まる。一時フォルダが消える前に、それを待つ。
	t.Cleanup(func() { <-done })

	require.Eventually(t, func() bool {
		_, err := os.Stat(f.path("ready-" + name))

		return err == nil
	}, 30*time.Second, 20*time.Millisecond)

	return done
}

// finish は、start で止めた実行を先へ進め、結果を返します。
func (f quietFixture) finish(t *testing.T, name string, done <-chan outcome) result {
	t.Helper()

	writeText(t, f.path("release-"+name), "")

	got := <-done
	require.NoError(t, got.err)

	return got.result
}

// requireAbsent は、path にファイルもフォルダもリンクも無いことを確かめます。
func requireAbsent(t *testing.T, path string) {
	t.Helper()

	_, err := os.Lstat(path)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// failure は、got が code で失敗し、ログの場所だけを 1 行で案内したことを確かめ、そのログを返します。
func (f quietFixture) failure(t *testing.T, got result, target, name string, code int) runLog {
	t.Helper()

	require.Equal(t, code, got.code)

	path, diagnostic, found := strings.Cut(got.stdout, " を読み込んでください")
	require.True(t, found, got.stdout)
	assert.Regexp(t, "^"+regexp.QuoteMeta(quietLogDirectory+"/"+target)+`\.[A-Za-z0-9]+$`, path)
	assert.Equal(t, "（make "+target+" が exit "+strconv.Itoa(code)+" で失敗）\n", diagnostic)

	content := readText(t, f.path(path))
	assert.Contains(t, content, "出力 "+name+"\n")
	assert.Contains(t, content, "診断 "+name+"\n")

	return runLog{path: path, content: content}
}

func TestQuietMake(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功時の出力を端末に表示せず、実行ログと固定パスの両方を残す", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			assert.Equal(t, result{}, f.runMake(t, "ai-probe", "RUN=成功"))

			logs, err := os.ReadDir(f.path(quietLogDirectory))
			require.NoError(t, err)
			require.Len(t, logs, 2)
			assert.Regexp(t, `^probe\.[A-Za-z0-9]+$`, logs[0].Name())
			assert.Regexp(t, `^probe\.[A-Za-z0-9]+$`, logs[1].Name())
			assert.Equal(t, "出力 成功\n診断 成功\n", readText(t, f.latest()))
			assert.Equal(t, "出力 成功\n診断 成功\n", readText(t, f.path(quietLogDirectory, logs[0].Name())))
			assert.Equal(t, "出力 成功\n診断 成功\n", readText(t, f.path(quietLogDirectory, logs[1].Name())))
		})

		t.Run("clean-ai-logs はログを削除して再作成しない", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			f.runMake(t, "ai-probe", "RUN=削除")
			require.FileExists(t, f.latest())

			assert.Equal(t, result{}, f.runMake(t, "clean-ai-logs"))
			requireAbsent(t, f.path(quietLogDirectory))
		})

		t.Run("ai-clean-ai-logs はログを削除して再作成しない", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			f.runMake(t, "ai-probe", "RUN=削除")
			require.FileExists(t, f.latest())

			assert.Equal(t, result{}, f.runMake(t, "ai-clean-ai-logs"))
			requireAbsent(t, f.path(quietLogDirectory))
		})

		t.Run("Codex ラッパー経由でも成功は無出力になる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, result{}, newQuietFixture(t).wrapper(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同時実行のログを分離し、完了した実行だけで固定パスを更新する", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			direct := f.runMake(t, "probe", "RUN=直接", "FAIL=1")
			require.NotZero(t, direct.code)

			require.NoError(t, os.Mkdir(f.path(quietLogDirectory), 0o750))
			writeText(t, f.latest(), "従来のログ\n")

			first, second := f.start(t, "一"), f.start(t, "二")
			assert.Equal(t, "従来のログ\n", readText(t, f.latest()))

			one := f.failure(t, f.finish(t, "一", first), "probe", "一", direct.code)
			assert.NotContains(t, one.content, "二")
			assert.Equal(t, one.content, readText(t, f.latest()))

			two := f.failure(t, f.finish(t, "二", second), "probe", "二", direct.code)
			assert.NotEqual(t, one.path, two.path)
			assert.NotContains(t, two.content, "一")
			assert.Equal(t, two.content, readText(t, f.latest()))
			assert.Equal(t, one.content, readText(t, f.path(one.path)))
		})

		t.Run("ログの準備に失敗した場合はターゲットを起動しない", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			writeText(t, f.path(quietLogDirectory), "通常ファイル\n")

			got := f.runMake(t, "ai-probe", "RUN=起動しない")
			assert.NotZero(t, got.code)
			assert.Empty(t, got.stdout)
			assert.NotEmpty(t, got.stderr)
			requireAbsent(t, f.path("ready-起動しない"))
		})

		t.Run("固定パスを更新できなくても失敗した実行のログを残す", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			require.NoError(t, os.MkdirAll(f.latest(), 0o750))

			direct := f.runMake(t, "probe", "FAIL=1")
			f.failure(t, f.runMake(t, "ai-probe", "RUN=失敗", "FAIL=1"), "probe", "失敗", direct.code)

			entries, err := os.ReadDir(f.latest())
			require.NoError(t, err)
			assert.Empty(t, entries)
		})

		t.Run("Codex ラッパー経由の失敗で実行ログを案内する", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			writeText(t, f.path("Makefile"), quietMakefile+"\nRUN := ラッパー\nFAIL := 1\n")

			direct := f.runMake(t, "scripts-test")
			f.failure(t, f.wrapper(t), "scripts-test", "ラッパー", direct.code)
		})
	})
}

func TestGoTestFails(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定のパスのログから失敗だけを抜き出す", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			require.NoError(t, os.Mkdir(f.path(quietLogDirectory), 0o750))
			writeText(t, f.path(quietLogDirectory, "go-test.txt"), "ok\tpkg\nFAIL 既定\n")

			assert.Equal(t, result{stdout: "FAIL 既定\n"}, f.runMake(t, "go-test-fails"))
		})

		t.Run("空白のある指定パスのログを読む", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			require.NoError(t, os.Mkdir(f.path(quietLogDirectory), 0o750))
			writeText(t, f.path(quietLogDirectory, "指定 ログ.txt"), "ok\tpkg\nFAIL 指定\n")

			assert.Equal(t, result{stdout: "FAIL 指定\n"}, f.runMake(t, "go-test-fails", "LOG="+quietLogDirectory+"/指定 ログ.txt"))
		})

		t.Run("標準入力のログを読む", func(t *testing.T) {
			t.Parallel()

			f := newQuietFixture(t)
			got, err := f.command("ok\tpkg\nFAIL 標準入力\n", "make", "--no-print-directory", "go-test-fails", "LOG=-").execute(t.Context())
			require.NoError(t, err)

			assert.Equal(t, result{stdout: "FAIL 標準入力\n"}, got)
		})
	})
}

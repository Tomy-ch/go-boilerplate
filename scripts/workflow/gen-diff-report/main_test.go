package main

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

type repository struct{ dir string }

func (r repository) Output(ctx context.Context, _ string, _ []string, name string, args []string) ([]byte, error) {
	env := []string{
		"GIT_DIR=" + filepath.Join(r.dir, ".git"),
		"GIT_WORK_TREE=" + r.dir,
		"GIT_INDEX_FILE=" + filepath.Join(r.dir, ".git", "index"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}

	return exec.OS{}.Output(ctx, r.dir, env, name, args)
}

func (r repository) git(t *testing.T, args ...string) string {
	t.Helper()

	isolated := []string{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}
	out, err := r.Output(t.Context(), "", nil, "git", append(isolated, args...))
	require.NoError(t, err)

	return strings.TrimSpace(string(out))
}

func (r repository) write(t *testing.T, rel, text string) {
	t.Helper()

	target := filepath.Join(r.dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
	require.NoError(t, os.WriteFile(target, []byte(text), 0o600))
}

func (r repository) commit(t *testing.T) string {
	t.Helper()

	r.git(t, "add", "--all")
	r.git(t, "commit", "--quiet", "-m", "change")

	return r.git(t, "rev-parse", "HEAD")
}

func newRepository(t *testing.T) repository {
	t.Helper()

	repo := repository{dir: t.TempDir()}
	repo.git(t, "init", "--quiet", "-b", "base")
	repo.write(t, "src/a", "one\n")
	repo.write(t, "src/gen/a", "one\n")
	repo.commit(t)

	return repo
}

func environment(overrides map[string]string) func(string) string {
	values := map[string]string{
		"LABEL": "sample output", "SOURCE_NAME": "the source", "COMMAND": "make sample",
		"SOURCE": "^src/", "GENERATED": "^src/gen/", "GENERATOR": "^tool/",
	}
	maps.Copy(values, overrides)

	return func(name string) string { return values[name] }
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系: base だけが進めた源は数えず、見出しと本文を書く", func(t *testing.T) {
		t.Parallel()

		repo := newRepository(t)
		repo.git(t, "switch", "--quiet", "-c", "pr")
		repo.write(t, "src/gen/a", "edited\n")
		head := repo.commit(t)
		repo.git(t, "switch", "--quiet", "base")
		repo.write(t, "src/b", "base only\n")
		base := repo.commit(t)
		repo.git(t, "switch", "--quiet", "pr")
		repo.write(t, "src/gen/a", "one\n")
		repo.git(t, "add", "--all")

		out, output := filepath.Join(t.TempDir(), "body.md"), filepath.Join(t.TempDir(), "output")

		var stdout bytes.Buffer

		require.NoError(t, run(t.Context(), repo, environment(map[string]string{
			"BASE_SHA": base, "HEAD_SHA": head, "GITHUB_OUTPUT": output,
		}), []string{"-out", out}, &stdout))

		body, err := os.ReadFile(out) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		title, err := os.ReadFile(output) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)

		assert.Contains(t, string(body), "must not be hand-edited")
		assert.Contains(t, string(body), "M src/gen/a\n")
		assert.Equal(t, "title=## ✋ sample output does not match its generator\n", string(title))
		assert.Empty(t, stdout.String())
	})

	t.Run("正常系: PR の差分を読めなければ、警告を出して原因を不明とする", func(t *testing.T) {
		t.Parallel()

		repo := newRepository(t)
		repo.git(t, "rm", "--quiet", "src/gen/a")

		out := filepath.Join(t.TempDir(), "body.md")

		var stdout bytes.Buffer

		require.NoError(t, run(t.Context(), repo, environment(map[string]string{
			"BASE_SHA": "missing", "HEAD_SHA": "HEAD", "GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output"),
		}), []string{"-out", out}, &stdout))

		body, err := os.ReadFile(out) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)

		assert.Contains(t, string(body), "the cause is unknown")
		assert.True(t, strings.HasPrefix(stdout.String(), "::warning::"))
	})

	t.Run("正常系: 差分が無ければ、PR の差分を読まずに無いと書く", func(t *testing.T) {
		t.Parallel()

		out := filepath.Join(t.TempDir(), "body.md")

		var stdout bytes.Buffer

		require.NoError(t, run(t.Context(), newRepository(t), environment(map[string]string{
			"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output"),
		}), []string{"-out", out}, &stdout))

		body, err := os.ReadFile(out) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)

		assert.Equal(t, "No differences in sample output were detected.\n", string(body))
		assert.Empty(t, stdout.String())
	})

	t.Run("異常系: 引数、環境変数、git、書き出し先のどれかが欠ければ失敗する", func(t *testing.T) {
		t.Parallel()

		repo := newRepository(t)
		drifted := newRepository(t)
		drifted.git(t, "rm", "--quiet", "src/gen/a")

		out := []string{"-out", filepath.Join(t.TempDir(), "body.md")}
		full := environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")})

		require.Error(t, run(t.Context(), repo, full, []string{"-unknown"}, &bytes.Buffer{}))
		require.ErrorIs(t, run(t.Context(), repo, full, nil, &bytes.Buffer{}), errNoOut)
		require.ErrorIs(t, run(t.Context(), repo, environment(map[string]string{"LABEL": ""}), out, &bytes.Buffer{}), errNoEnv)
		require.ErrorContains(t, run(t.Context(), repository{dir: t.TempDir()}, full, out, &bytes.Buffer{}), "作り直した差分")
		require.ErrorContains(t, run(t.Context(), repo, full, []string{"-out", t.TempDir()}, &bytes.Buffer{}), "本文を書き出せません")
		require.ErrorIs(t, run(t.Context(), drifted, full, out, failingWriter{}), errWrite)
	})
}

func Test_readRules(t *testing.T) {
	t.Parallel()

	t.Run("正常系: 環境変数を読む", func(t *testing.T) {
		t.Parallel()

		got, err := readRules(environment(map[string]string{"NOTE": "extra"}))
		require.NoError(t, err)

		assert.Equal(t, "sample output", got.label)
		assert.Equal(t, "the source", got.sourceName)
		assert.Equal(t, "make sample", got.command)
		assert.Equal(t, "extra", got.note)
		assert.Equal(t, "^src/", got.source.String())
		assert.Equal(t, "^src/gen/", got.generated.String())
		assert.Equal(t, "^tool/", got.generator.String())
	})

	t.Run("異常系: 欠けた環境変数の名前を示す", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"LABEL", "SOURCE_NAME", "COMMAND", "SOURCE", "GENERATED", "GENERATOR"} {
			_, err := readRules(environment(map[string]string{name: ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, name)
		}
	})

	t.Run("異常系: 正規表現でなければ失敗する", func(t *testing.T) {
		t.Parallel()

		_, err := readRules(environment(map[string]string{"SOURCE": "("}))
		require.ErrorContains(t, err, "SOURCE")
	})
}

func Test_readDrift(t *testing.T) {
	t.Parallel()

	t.Run("正常系: 足した、変えた、消したファイルを、改名としてまとめずに返す", func(t *testing.T) {
		t.Parallel()

		repo := newRepository(t)
		repo.write(t, "src/a", "two\n")
		repo.git(t, "mv", "src/gen/a", "src/gen/値")
		repo.git(t, "add", "--all")

		got, err := readDrift(t.Context(), repo)
		require.NoError(t, err)

		assert.ElementsMatch(t, []drift{
			{status: "M", path: "src/a"}, {status: "D", path: "src/gen/a"}, {status: "A", path: "src/gen/値"},
		}, got)
	})

	t.Run("異常系: git が失敗すれば失敗する", func(t *testing.T) {
		t.Parallel()

		_, err := readDrift(t.Context(), repository{dir: t.TempDir()})
		require.Error(t, err)
	})
}

func Test_readChanged(t *testing.T) {
	t.Parallel()

	t.Run("正常系: 改名は、前と後の両方のパスを返す", func(t *testing.T) {
		t.Parallel()

		repo := newRepository(t)
		base := repo.git(t, "rev-parse", "HEAD")
		repo.git(t, "mv", "src/a", "src/b")

		got, err := readChanged(t.Context(), repo, base, repo.commit(t))
		require.NoError(t, err)

		assert.ElementsMatch(t, []string{"src/a", "src/b"}, got)
	})

	t.Run("異常系: 比べる commit が無い、または読めなければ失敗する", func(t *testing.T) {
		t.Parallel()

		repo := newRepository(t)

		_, err := readChanged(t.Context(), repo, "", "HEAD")
		require.ErrorIs(t, err, errNoEnv)

		_, err = readChanged(t.Context(), repo, "missing", "HEAD")
		require.ErrorContains(t, err, "PR の差分")
	})
}

func Test_splitNull(t *testing.T) {
	t.Parallel()

	t.Run("正常系: NUL で分け、空の出力なら何も返さない", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{"a b", "c\nd"}, splitNull([]byte("a b\x00c\nd\x00")))
		assert.Empty(t, splitNull(nil))
	})
}

func Test_appendTitle(t *testing.T) {
	t.Parallel()

	t.Run("正常系: 前の手順の出力を残して足す", func(t *testing.T) {
		t.Parallel()

		name := filepath.Join(t.TempDir(), "output")
		require.NoError(t, os.WriteFile(name, []byte("first=1\n"), 0o600))
		require.NoError(t, appendTitle(name, "## T"))

		got, err := os.ReadFile(name) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		assert.Equal(t, "first=1\ntitle=## T\n", string(got))
	})

	t.Run("異常系: 出力のファイルが無い、または開けなければ失敗する", func(t *testing.T) {
		t.Parallel()

		require.ErrorIs(t, appendTitle("", "## T"), errNoEnv)
		require.ErrorContains(t, appendTitle(t.TempDir(), "## T"), "見出し")
	})
}

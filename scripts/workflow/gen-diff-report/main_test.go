package main

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

type repository struct{ dir string }

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

func (r repository) Output(ctx context.Context, _ string, extra []string, name string, args []string) ([]byte, error) {
	env := append([]string{
		"GIT_DIR=" + filepath.Join(r.dir, ".git"),
		"GIT_WORK_TREE=" + r.dir,
		"GIT_INDEX_FILE=" + filepath.Join(r.dir, ".git", "index"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}, extra...)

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

func readText(t *testing.T, name string) string {
	t.Helper()

	text, err := os.ReadFile(name) //nolint:gosec // テストの一時ディレクトリ
	require.NoError(t, err)

	return string(text)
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

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base だけが進めた源は数えず、見出しと本文を書く", func(t *testing.T) {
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

			body := readText(t, out)
			assert.Contains(t, body, "must not be hand-edited")
			assert.Contains(t, body, "M src/gen/a\n")
			assert.Equal(t, "title=## ✋ sample output does not match its generator\n", readText(t, output))
			assert.Empty(t, stdout.String())
		})

		t.Run("PR の差分を読めなければ、1 行の警告を出して原因を不明とする", func(t *testing.T) {
			t.Parallel()

			repo := newRepository(t)
			repo.git(t, "rm", "--quiet", "src/gen/a")

			out := filepath.Join(t.TempDir(), "body.md")

			var stdout bytes.Buffer

			require.NoError(t, run(t.Context(), repo, environment(map[string]string{
				"BASE_SHA": "missing", "HEAD_SHA": "HEAD", "GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output"),
			}), []string{"-out", out}, &stdout))

			assert.Contains(t, readText(t, out), "the cause is unknown")
			assert.True(t, strings.HasPrefix(stdout.String(), "::warning::"))
			assert.Equal(t, 1, strings.Count(stdout.String(), "\n"))
		})

		t.Run("差分が無ければ、PR の差分を読まずに無いと書く", func(t *testing.T) {
			t.Parallel()

			out := filepath.Join(t.TempDir(), "body.md")

			var stdout bytes.Buffer

			require.NoError(
				t,
				run(
					t.Context(),
					newRepository(t),
					environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}),
					[]string{"-out", out},
					&stdout,
				),
			)

			assert.Equal(t, "No differences in sample output were detected.\n", readText(t, out))
			assert.Empty(t, stdout.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない引数なら失敗する", func(t *testing.T) {
			t.Parallel()

			err := run(
				t.Context(),
				newRepository(t),
				environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}),
				[]string{"-unknown"},
				&bytes.Buffer{},
			)
			require.ErrorContains(t, err, "引数を読めません")
		})

		t.Run("書き出し先が無ければ、errNoOut を返す", func(t *testing.T) {
			t.Parallel()

			err := run(
				t.Context(),
				newRepository(t),
				environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}),
				nil,
				&bytes.Buffer{},
			)
			require.ErrorIs(t, err, errNoOut)
		})

		t.Run("環境変数が欠ければ、errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			err := run(
				t.Context(),
				newRepository(t),
				environment(map[string]string{"LABEL": ""}),
				[]string{"-out", filepath.Join(t.TempDir(), "body.md")},
				&bytes.Buffer{},
			)
			require.ErrorIs(t, err, errNoEnv)
		})

		t.Run("git のリポジトリでなければ、errDrift を返す", func(t *testing.T) {
			t.Parallel()

			err := run(
				t.Context(),
				repository{dir: t.TempDir()},
				environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}),
				[]string{"-out", filepath.Join(t.TempDir(), "body.md")},
				&bytes.Buffer{},
			)
			require.ErrorIs(t, err, errDrift)
		})

		t.Run("本文を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := run(
				t.Context(),
				newRepository(t),
				environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}),
				[]string{"-out", t.TempDir()},
				&bytes.Buffer{},
			)
			require.ErrorIs(t, err, syscall.EISDIR)
		})

		t.Run("警告を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			repo := newRepository(t)
			repo.git(t, "rm", "--quiet", "src/gen/a")

			err := run(
				t.Context(),
				repo,
				environment(map[string]string{"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}),
				[]string{"-out", filepath.Join(t.TempDir(), "body.md")},
				failingWriter{},
			)
			require.ErrorIs(t, err, errWrite)
		})

		t.Run("見出しを渡せなければ、本文を書いた後に失敗する", func(t *testing.T) {
			t.Parallel()

			out := filepath.Join(t.TempDir(), "body.md")

			err := run(t.Context(), newRepository(t), environment(nil), []string{"-out", out}, &bytes.Buffer{})
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "GITHUB_OUTPUT")
			assert.FileExists(t, out)
		})
	})
}

func Test_readRules(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数がそろっていれば、対応する欄に入れる", func(t *testing.T) {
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("LABEL が無ければ、名前を示して errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"LABEL": ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "LABEL")
		})

		t.Run("SOURCE_NAME が無ければ、名前を示して errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"SOURCE_NAME": ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "SOURCE_NAME")
		})

		t.Run("COMMAND が無ければ、名前を示して errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"COMMAND": ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "COMMAND")
		})

		t.Run("SOURCE が無ければ、名前を示して errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"SOURCE": ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "SOURCE")
		})

		t.Run("GENERATED が無ければ、名前を示して errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"GENERATED": ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "GENERATED")
		})

		t.Run("GENERATOR が無ければ、名前を示して errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"GENERATOR": ""}))
			require.ErrorIs(t, err, errNoEnv)
			require.ErrorContains(t, err, "GENERATOR")
		})

		t.Run("正規表現でなければ、名前を示して errPattern を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readRules(environment(map[string]string{"SOURCE": "("}))
			require.ErrorIs(t, err, errPattern)
			require.ErrorContains(t, err, "SOURCE")
		})
	})
}

func Test_readDrift(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("index に載せた差分だけを、改名としてまとめずに返す", func(t *testing.T) {
			t.Parallel()

			repo := newRepository(t)
			repo.git(t, "mv", "src/gen/a", "src/gen/値")
			repo.write(t, "src/a", "not staged\n")

			got, err := readDrift(t.Context(), repo)
			require.NoError(t, err)

			assert.ElementsMatch(t, []drift{{status: "D", path: "src/gen/a"}, {status: "A", path: "src/gen/値"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git のリポジトリでなければ、errDrift を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readDrift(t.Context(), repository{dir: t.TempDir()})
			require.ErrorIs(t, err, errDrift)
		})
	})
}

func Test_readChanged(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改名は、前と後の両方のパスを返す", func(t *testing.T) {
			t.Parallel()

			repo := newRepository(t)
			base := repo.git(t, "rev-parse", "HEAD")
			repo.git(t, "mv", "src/a", "src/b")

			got, err := readChanged(t.Context(), repo, base, repo.commit(t))
			require.NoError(t, err)

			assert.ElementsMatch(t, []string{"src/a", "src/b"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base が空なら、errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readChanged(t.Context(), newRepository(t), "", "HEAD")
			require.ErrorIs(t, err, errNoEnv)
		})

		t.Run("head が空なら、errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readChanged(t.Context(), newRepository(t), "HEAD", "")
			require.ErrorIs(t, err, errNoEnv)
		})

		t.Run("commit が見つからなければ、errChanged を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readChanged(t.Context(), newRepository(t), "missing", "HEAD")
			require.ErrorIs(t, err, errChanged)
		})
	})
}

func Test_splitNull(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"a b", "c\nd"}, splitNull([]byte("a b\x00c\nd\x00")))
	assert.Empty(t, splitNull(nil))
}

func Test_appendTitle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の手順の出力を残して足す", func(t *testing.T) {
			t.Parallel()

			name := filepath.Join(t.TempDir(), "output")
			require.NoError(t, os.WriteFile(name, []byte("first=1\n"), 0o600))

			require.NoError(t, appendTitle(name, "## T"))

			assert.Equal(t, "first=1\ntitle=## T\n", readText(t, name))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出力のファイルの名前が無ければ、errNoEnv を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, appendTitle("", "## T"), errNoEnv)
		})

		t.Run("出力のファイルを開けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, appendTitle(t.TempDir(), "## T"), syscall.EISDIR)
		})
	})
}

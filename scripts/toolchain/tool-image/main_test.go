package main

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const goImage = "localhost/gobp-tools/go_tools:"

var (
	errBuild  = xerrors.New("組み立ての失敗")
	errDaemon = xerrors.New("daemon の失敗")
	errRemove = xerrors.New("名前を外す失敗")
	errNoGh   = xerrors.New("gh が無い")
)

// fakeDocker は、docker と gh の代わりです。onBuild は、組み立ての間に起きることを表します。
type fakeDocker struct {
	images     map[string]bool
	calls      []string
	buildEnv   []string
	onBuild    func(image string) error
	inspectErr error
	removeErr  error
	token      string
}

func (f *fakeDocker) run(_ context.Context, stdout, stderr io.Writer, env []string, name string, args ...string) error {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	last := args[len(args)-1]

	switch {
	case name == "gh":
		if f.token == "" {
			return errNoGh
		}

		_, err := io.WriteString(stdout, f.token+"\n")

		return err
	case args[0] == "compose":
		f.buildEnv = env
		_, _ = io.WriteString(stdout, "組み立ての記録\n")
		image := "localhost/gobp-tools/" + strings.TrimSuffix(last, "_runner") + "_tools:" + strings.TrimPrefix(env[0], tagVariable+"=")

		if f.onBuild != nil {
			if err := f.onBuild(image); err != nil {
				return err
			}
		}

		f.images[image] = true

		return nil
	case args[1] == "rm":
		delete(f.images, last)

		return f.removeErr
	case f.inspectErr != nil:
		_, _ = io.WriteString(stderr, "Cannot connect to the Docker daemon")

		return f.inspectErr
	case !f.images[last]:
		_, _ = io.WriteString(stderr, "Error response from daemon: No such image: "+last)

		return errDaemon
	}

	return nil
}

// builds は、組み立ての命令だけを返します。
func (f *fakeDocker) builds() []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(call string) bool { return !strings.HasPrefix(call, "docker compose") })
}

func newBuilder(root string, docker *fakeDocker) builder {
	if docker.images == nil {
		docker.images = map[string]bool{}
	}

	return builder{root: root, getenv: func(string) string { return "" }, run: docker.run, log: io.Discard}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いイメージだけを組み、標準出力にはタグだけを書く", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]bool{goImage + tag: true}}

			var out bytes.Buffer
			require.NoError(t, run(t.Context(), []string{"go_runner", "node_runner"}, &out, newBuilder(root, docker)))

			assert.Equal(t, tag+"\n", out.String())
			assert.Equal(t, []string{"docker compose -f docker-compose.yaml -f docker/tools/compose.yaml build node_runner"}, docker.builds())
		})

		t.Run("確かめるだけなら、docker を呼ばない", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{}

			var out bytes.Buffer
			require.NoError(t, run(t.Context(), []string{"-check"}, &out, newBuilder(newTree(t), docker)))

			assert.Contains(t, out.String(), "✅")
			assert.Empty(t, docker.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が誤りなら失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.Context(), nil, io.Discard, newBuilder(newTree(t), &fakeDocker{})), errUsage)
		})

		t.Run("入力を読めなければ、確かめるだけでも失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, dockerfilePath, "FROM a\n")

			require.ErrorIs(t, run(t.Context(), []string{"-check"}, io.Discard, newBuilder(root, &fakeDocker{})), errNoInput)
		})

		t.Run("知らない service なら、何も組まずに失敗する", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{}
			err := run(t.Context(), []string{"go_runner", "absent"}, io.Discard, newBuilder(newTree(t), docker))

			require.ErrorIs(t, err, errUnknownService)
			assert.Empty(t, docker.calls)
		})

		t.Run("組めなければ、タグを書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{onBuild: func(string) error { return errBuild }}

			var out bytes.Buffer
			require.ErrorIs(t, run(t.Context(), []string{"go_runner"}, &out, newBuilder(newTree(t), docker)), errBuild)

			assert.Empty(t, out.String())
		})
	})
}

func Test_parseArgs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定と service を読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseArgs([]string{"-build", "-clean", "a", "b"})

			require.NoError(t, err)
			assert.Equal(t, options{build: true, clean: true, services: []string{"a", "b"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("service が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			requireUsage(t, "-build")
		})

		t.Run("-check に service を付ければ失敗する", func(t *testing.T) {
			t.Parallel()

			requireUsage(t, "-check", "a")
		})

		t.Run("-check と -build を同時に付ければ失敗する", func(t *testing.T) {
			t.Parallel()

			requireUsage(t, "-check", "-build")
		})

		t.Run("-clean だけなら失敗する", func(t *testing.T) {
			t.Parallel()

			requireUsage(t, "-clean", "a")
		})

		t.Run("知らない指定は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUsage(t, "-nope", "a")
		})
	})
}

func Test_builder_key(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数の platform を入力に含める", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			b := newBuilder(root, &fakeDocker{})
			b.getenv = func(name string) string { return map[string]string{platformVariable: "linux/amd64"}[name] }

			got, err := b.key()

			require.NoError(t, err)
			assert.Equal(t, key(t, root, "linux/amd64"), got)
		})

		t.Run("token が変わっても、同じタグになる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			b := newBuilder(root, &fakeDocker{})
			b.getenv = func(name string) string { return map[string]string{tokenVariable: "secret"}[name] }

			got, err := b.key()

			require.NoError(t, err)
			assert.Equal(t, key(t, root, ""), got)
		})
	})
}

func Test_builder_images(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("service の順に、タグを付けた名前を返す", func(t *testing.T) {
			t.Parallel()

			got, err := newBuilder(newTree(t), &fakeDocker{}).images([]string{"node_runner", "go_runner"}, "x")

			require.NoError(t, err)
			assert.Equal(t, []string{"localhost/gobp-tools/node_tools:x", goImage + "x"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元で組む名前でない service は失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(newTree(t), &fakeDocker{}).images([]string{"other"}, "x")

			require.ErrorIs(t, err, errUnknownService)
		})

		t.Run("YAML として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, overridePath, "services: [\n")

			_, err := newBuilder(root, &fakeDocker{}).images([]string{"go_runner"}, "x")

			require.ErrorContains(t, err, overridePath)
		})

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(t.TempDir(), &fakeDocker{}).images([]string{"go_runner"}, "x")

			require.Error(t, err)
		})
	})
}

func Test_builder_prepare(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在れば組まない", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]bool{goImage + "x": true}}

			require.NoError(t, newBuilder(newTree(t), docker).prepare(t.Context(), "go_runner", goImage+"x", "x", options{}))
			assert.Empty(t, docker.builds())
		})

		t.Run("組み直しの指定なら、在っても組む", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]bool{goImage + tag: true}}

			require.NoError(t, newBuilder(root, docker).prepare(t.Context(), "go_runner", goImage+tag, tag, options{build: true}))
			assert.Len(t, docker.builds(), 1)
		})

		t.Run("別の窓が先に組み終えて失敗したときは、成功とする", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{}
			docker.onBuild = func(image string) error {
				docker.images[image] = true

				return errBuild
			}

			require.NoError(t, newBuilder(root, docker).prepare(t.Context(), "go_runner", goImage+tag, tag, options{}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み直しの失敗は、前からのイメージが在っても返す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]bool{goImage + "x": true}, onBuild: func(string) error { return errBuild }}
			err := newBuilder(newTree(t), docker).prepare(t.Context(), "go_runner", goImage+"x", "x", options{build: true})

			require.ErrorIs(t, err, errBuild)
		})

		t.Run("有無を確かめられなければ、無いとせずに失敗する", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{inspectErr: errDaemon}
			err := newBuilder(newTree(t), docker).prepare(t.Context(), "go_runner", goImage+"x", "x", options{})

			require.ErrorIs(t, err, errDaemon)
			assert.Empty(t, docker.builds())
		})

		t.Run("組む間に入力が変われば、名前を外して失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{onBuild: func(string) error {
				write(t, root, "mise.toml", "go = 2\n")

				return nil
			}}
			err := newBuilder(root, docker).prepare(t.Context(), "go_runner", goImage+tag, tag, options{})

			require.ErrorIs(t, err, errInputsChanged)
			assert.Empty(t, docker.images)
		})

		t.Run("組んだ後に入力を読めなければ、名前を外して失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{onBuild: func(string) error {
				write(t, root, dockerfilePath, "FROM a\n")

				return nil
			}}
			err := newBuilder(root, docker).prepare(t.Context(), "go_runner", goImage+tag, tag, options{})

			require.ErrorIs(t, err, errNoInput)
			assert.Empty(t, docker.images)
		})
	})
}

func Test_builder_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るかを返す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(t.TempDir(), &fakeDocker{images: map[string]bool{"a:1": true}})

			found, err := b.exists(t.Context(), "a:1")
			require.NoError(t, err)
			assert.True(t, found)

			found, err = b.exists(t.Context(), "a:2")
			require.NoError(t, err)
			assert.False(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いほかの理由で失敗すれば、docker の文面と一緒に返す", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(t.TempDir(), &fakeDocker{inspectErr: errDaemon}).exists(t.Context(), "a:1")

			require.ErrorIs(t, err, errDaemon)
			assert.ErrorContains(t, err, "Cannot connect")
		})
	})
}

func Test_builder_build(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み立ての記録を、ログへ出す", func(t *testing.T) {
			t.Parallel()

			var log bytes.Buffer
			b := newBuilder(t.TempDir(), &fakeDocker{})
			b.log = &log

			require.NoError(t, b.build(t.Context(), "go_runner", "x", false))
			assert.Contains(t, log.String(), "組み立ての記録")
		})

		t.Run("clean なら、cache を使わず元のイメージも取り直す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{}

			require.NoError(t, newBuilder(t.TempDir(), docker).build(t.Context(), "go_runner", "x", true))
			require.Len(t, docker.builds(), 1)
			assert.Contains(t, docker.builds()[0], "build --no-cache --pull go_runner")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した service を示す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{onBuild: func(string) error { return errBuild }}
			err := newBuilder(t.TempDir(), docker).build(t.Context(), "go_runner", "x", false)

			require.ErrorIs(t, err, errBuild)
			assert.ErrorContains(t, err, "go_runner")
		})
	})
}

func Test_builder_buildEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("token が無ければ gh から借りる", func(t *testing.T) {
			t.Parallel()

			got := newBuilder(t.TempDir(), &fakeDocker{token: "borrowed"}).buildEnv(t.Context(), "x")

			assert.Equal(t, []string{"TOOL_IMAGE_TAG=x", "GITHUB_TOKEN=borrowed"}, got)
		})

		t.Run("token が在れば gh を呼ばない", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{token: "borrowed"}
			b := newBuilder(t.TempDir(), docker)
			b.getenv = func(string) string { return "own" }

			assert.Equal(t, []string{"TOOL_IMAGE_TAG=x"}, b.buildEnv(t.Context(), "x"))
			assert.Empty(t, docker.calls)
		})

		t.Run("借りられなければ、token なしで組む", func(t *testing.T) {
			t.Parallel()

			got := newBuilder(t.TempDir(), &fakeDocker{}).buildEnv(t.Context(), "x")

			assert.Equal(t, []string{"TOOL_IMAGE_TAG=x"}, got)
		})
	})
}

func Test_builder_discard(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前を外し、元の理由を返す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]bool{"a:1": true}}

			require.ErrorIs(t, newBuilder(t.TempDir(), docker).discard(t.Context(), "a:1", errInputsChanged), errInputsChanged)
			assert.Empty(t, docker.images)
		})

		t.Run("外せなければ、残った名前も示す", func(t *testing.T) {
			t.Parallel()

			err := newBuilder(t.TempDir(), &fakeDocker{removeErr: errRemove}).discard(t.Context(), "a:1", errInputsChanged)

			require.ErrorIs(t, err, errInputsChanged)
			require.ErrorIs(t, err, errRemove)
			assert.ErrorContains(t, err, "a:1")
		})
	})
}

func Test_execute(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("足した環境変数で動かし、出力を分けて渡す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			err := execute(t.Context(), &stdout, &stderr, []string{"TOOL_IMAGE_TEST=x"}, "sh", "-c", `echo "$TOOL_IMAGE_TEST"; echo e >&2`)

			require.NoError(t, err)
			assert.Equal(t, "x\n", stdout.String())
			assert.Equal(t, "e\n", stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したコマンドの名前を示す", func(t *testing.T) {
			t.Parallel()

			err := execute(t.Context(), io.Discard, io.Discard, nil, "sh", "-c", "exit 3")

			require.ErrorContains(t, err, "sh")
		})
	})
}

func requireUsage(t *testing.T, args ...string) {
	t.Helper()

	_, err := parseArgs(args)
	require.ErrorIs(t, err, errUsage)
}

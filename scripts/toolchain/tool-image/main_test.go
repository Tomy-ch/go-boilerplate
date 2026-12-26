package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const (
	goImage   = "localhost/gobp-tools/go_tools:"
	nodeImage = "localhost/gobp-tools/node_tools:"
	goBuilt   = "own-go_runner"

	noCompatibility = "COMPOSE_COMPATIBILITY=false"
	noPlatform      = "DOCKER_DEFAULT_PLATFORM="
)

var (
	errBuild  = xerrors.New("組み立ての失敗")
	errDaemon = xerrors.New("daemon の失敗")
	errRemove = xerrors.New("名前を外す失敗")
	errTag    = xerrors.New("名前を付ける失敗")
	errNoGh   = xerrors.New("gh が無い")
)

// fakeDocker の images は、名前から中身を引きます。onBuild と onTag は、その命令の間に起きることを表します。
type fakeDocker struct {
	images     map[string]string
	calls      []string
	onBuild    func() error
	onTag      func() error
	inspectErr error
	removeErr  error
	token      string
}

func (f *fakeDocker) run(_ context.Context, stdout, stderr io.Writer, _ []string, name string, args ...string) error {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))

	switch {
	case name == "gh":
		if f.token == "" {
			return errNoGh
		}

		_, err := io.WriteString(stdout, f.token+"\n")

		return err
	case args[0] == "compose":
		return f.build(stdout, args)
	}

	last := args[len(args)-1]
	if _, ok := f.images[args[2]]; !ok && f.inspectErr == nil {
		_, _ = io.WriteString(stderr, "Error response from daemon: No such image: "+args[2])

		return errDaemon
	}

	switch args[1] {
	case "tag":
		if f.onTag != nil {
			if err := f.onTag(); err != nil {
				_, _ = io.WriteString(stderr, "already exists")

				return err
			}
		}

		f.images[last] = f.images[args[2]]
	case "rm":
		if f.removeErr != nil {
			return f.removeErr
		}

		delete(f.images, last)
	case "inspect":
		if f.inspectErr != nil {
			_, _ = io.WriteString(stderr, "Cannot connect to the Docker daemon")

			return f.inspectErr
		}
	}

	return nil
}

func (f *fakeDocker) build(stdout io.Writer, args []string) error {
	_, _ = io.WriteString(stdout, "組み立ての記録\n")

	for _, service := range args[slices.Index(args, "build")+1:] {
		if !strings.HasPrefix(service, "--") {
			f.images[args[2]+"-"+service] = "組んだ " + service
		}
	}

	if f.onBuild != nil {
		return f.onBuild()
	}

	return nil
}

func (f *fakeDocker) builds() []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(call string) bool { return !strings.HasPrefix(call, "docker compose") })
}

func newBuilder(root string, docker *fakeDocker) builder {
	if docker.images == nil {
		docker.images = map[string]string{}
	}

	return builder{root: root, project: "own", getenv: func(string) string { return "" }, run: docker.run, log: io.Discard}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いイメージだけを組み、標準出力にはタグだけを書く", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]string{goImage + tag: "前から在る"}}

			var out bytes.Buffer
			require.NoError(t, run(t.Context(), []string{"go_runner", "node_runner"}, &out, newBuilder(root, docker)))

			assert.Equal(t, tag+"\n", out.String())
			assert.Equal(t, []string{"docker compose -p own -f docker-compose.yaml build node_runner"}, docker.builds())
			assert.Equal(t, map[string]string{goImage + tag: "前から在る", nodeImage + tag: "組んだ node_runner"}, docker.images)
		})

		t.Run("全部在れば組まない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			docker := &fakeDocker{images: map[string]string{goImage + key(t, root, ""): "前から在る"}}

			require.NoError(t, run(t.Context(), []string{"go_runner"}, io.Discard, newBuilder(root, docker)))
			assert.Empty(t, docker.builds())
		})

		t.Run("組み直しの指定なら、在っても 1 回でまとめて組み、名前を付け替える", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]string{goImage + tag: "前から在る"}}

			require.NoError(t, run(t.Context(), []string{"-build", "go_runner", "node_runner"}, io.Discard, newBuilder(root, docker)))

			assert.Equal(t, []string{"docker compose -p own -f docker-compose.yaml build go_runner node_runner"}, docker.builds())
			assert.Equal(t, map[string]string{goImage + tag: "組んだ go_runner", nodeImage + tag: "組んだ node_runner"}, docker.images)
		})

		t.Run("確かめるだけなら、docker を呼ばない", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{}

			var out bytes.Buffer
			require.NoError(t, run(t.Context(), []string{"-check"}, &out, newBuilder(newTree(t), docker)))

			assert.NotEmpty(t, out.String())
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

		t.Run("有無を確かめられなければ、組まずに失敗する", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{inspectErr: errDaemon}

			require.ErrorIs(t, run(t.Context(), []string{"go_runner"}, io.Discard, newBuilder(newTree(t), docker)), errDaemon)
			assert.Empty(t, docker.builds())
		})

		t.Run("組めなければ、タグを書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{onBuild: func() error { return errBuild }}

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

func Test_builder_runners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("service の順に、タグを付けた名前を返す", func(t *testing.T) {
			t.Parallel()

			got, err := newBuilder(newTree(t), &fakeDocker{}).runners([]string{"node_runner", "go_runner"}, "x")

			require.NoError(t, err)
			assert.Equal(t, []runner{{service: "node_runner", image: nodeImage + "x"}, {service: "go_runner", image: goImage + "x"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上流のイメージを名指す service は失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(newTree(t), &fakeDocker{}).runners([]string{"other"}, "x")

			require.ErrorIs(t, err, errUnknownService)
		})

		t.Run("タグの後ろに別の式が続く service は失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(newTree(t), &fakeDocker{}).runners([]string{"joined"}, "x")

			require.ErrorIs(t, err, errUnknownService)
		})

		t.Run("文書が 2 つ在れば失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, overridePath, override+"---\nservices: {}\n")

			_, err := newBuilder(root, &fakeDocker{}).runners([]string{"go_runner"}, "x")

			require.ErrorIs(t, err, errDocuments)
		})

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(t.TempDir(), &fakeDocker{}).runners([]string{"go_runner"}, "x")

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_decodeDocument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つの文書を読む", func(t *testing.T) {
			t.Parallel()

			var got map[string]int

			require.NoError(t, decodeDocument([]byte("---\na: 1\n"), &got))
			assert.Equal(t, map[string]int{"a": 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("YAML として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			var got map[string]int
			err := decodeDocument([]byte("a: [\n"), &got)

			require.Error(t, err)
			require.NotErrorIs(t, err, errDocuments)
		})

		t.Run("2 つ目の文書が在れば、捨てずに失敗する", func(t *testing.T) {
			t.Parallel()

			var got map[string]int

			require.ErrorIs(t, decodeDocument([]byte("a: 1\n---\na: 2\n"), &got), errDocuments)
		})
	})
}

func Test_builder_missing(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いものだけを、元の順で返す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(t.TempDir(), &fakeDocker{images: map[string]string{"b:1": ""}})

			got, err := b.missing(t.Context(), []runner{{image: "c:1"}, {image: "b:1"}, {image: "a:1"}})

			require.NoError(t, err)
			assert.Equal(t, []runner{{image: "c:1"}, {image: "a:1"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を確かめられなければ、無いとせずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newBuilder(t.TempDir(), &fakeDocker{inspectErr: errDaemon}).missing(t.Context(), []runner{{image: "a:1"}})

			require.ErrorIs(t, err, errDaemon)
		})
	})
}

func Test_builder_prepare(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み終えるまで共有の名前を付けず、組み立ての名前は残さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{}
			docker.onBuild = func() error {
				assert.NotContains(t, docker.images, goImage+tag)

				return nil
			}

			require.NoError(t, newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{}))
			assert.Equal(t, map[string]string{goImage + tag: "組んだ go_runner"}, docker.images)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組めなければ、共有の名前に触らずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]string{goImage + tag: "別の窓が組んだ"}}
			docker.onBuild = func() error {
				write(t, root, "mise.toml", "go = 2\n")

				return errBuild
			}

			err := newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{})

			require.ErrorIs(t, err, errBuild)
			assert.Equal(t, map[string]string{goImage + tag: "別の窓が組んだ"}, docker.images)
		})

		t.Run("組む間に入力が変われば、共有の名前に触らずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]string{goImage + tag: "別の窓が組んだ"}}
			docker.onBuild = func() error {
				write(t, root, "mise.toml", "go = 2\n")

				return nil
			}

			err := newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{})

			require.ErrorIs(t, err, errInputsChanged)
			assert.Equal(t, map[string]string{goImage + tag: "別の窓が組んだ"}, docker.images)
		})

		t.Run("組む間に入力が変われば、無かった名前を一度も付けない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{
				onBuild: func() error {
					write(t, root, "mise.toml", "go = 2\n")

					return nil
				},
				onTag: func() error { return errTag },
			}

			err := newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{})

			require.ErrorIs(t, err, errInputsChanged)
			assert.Empty(t, docker.images)
		})

		t.Run("組んだ後に入力を読めなければ、無かった名前を一度も付けない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{
				onBuild: func() error {
					write(t, root, dockerfilePath, "FROM a\n")

					return nil
				},
				onTag: func() error { return errTag },
			}

			err := newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{})

			require.ErrorIs(t, err, errNoInput)
			assert.Empty(t, docker.images)
		})

		t.Run("組んだ後に入力を読めなければ、共有の名前に触らずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{images: map[string]string{goImage + tag: "別の窓が組んだ"}}
			docker.onBuild = func() error {
				write(t, root, dockerfilePath, "FROM a\n")

				return nil
			}

			err := newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{})

			require.ErrorIs(t, err, errNoInput)
			assert.Equal(t, map[string]string{goImage + tag: "別の窓が組んだ"}, docker.images)
		})

		t.Run("名前を付けられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			tag := key(t, root, "")
			docker := &fakeDocker{onTag: func() error { return errTag }}

			err := newBuilder(root, docker).prepare(t.Context(), []runner{{service: "go_runner", image: goImage + tag}}, tag, options{})

			require.ErrorIs(t, err, errTag)
			assert.Empty(t, docker.images)
		})
	})
}

func Test_builder_publish(t *testing.T) {
	t.Parallel()

	r := runner{service: "go_runner", image: "a:1"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在る名前は置き換えない", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]string{goBuilt: "自分", "a:1": "別の窓"}}

			require.NoError(t, newBuilder(t.TempDir(), docker).publish(t.Context(), r, false))
			assert.Equal(t, "別の窓", docker.images["a:1"])
		})

		t.Run("置き換える指定なら、在る名前を付け替える", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]string{goBuilt: "自分", "a:1": "別の窓"}}

			require.NoError(t, newBuilder(t.TempDir(), docker).publish(t.Context(), r, true))
			assert.Equal(t, "自分", docker.images["a:1"])
		})

		t.Run("別の窓が同時に付けて失敗したときは、その名前を使う", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]string{goBuilt: "自分"}}
			docker.onTag = func() error {
				docker.images["a:1"] = "別の窓"

				return errTag
			}

			require.NoError(t, newBuilder(t.TempDir(), docker).publish(t.Context(), r, false))
			assert.Equal(t, "別の窓", docker.images["a:1"])
		})

		t.Run("同時に付けて失敗し、名前も無ければ、付け直す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]string{goBuilt: "自分"}}
			docker.onTag = func() error {
				docker.onTag = nil

				return errTag
			}

			require.NoError(t, newBuilder(t.TempDir(), docker).publish(t.Context(), r, false))
			assert.Equal(t, "自分", docker.images["a:1"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗が続けば、docker の文面と一緒に返す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]string{goBuilt: "自分"}, onTag: func() error { return errTag }}
			err := newBuilder(t.TempDir(), docker).publish(t.Context(), r, true)

			require.ErrorIs(t, err, errTag)
			require.ErrorContains(t, err, "already exists")
			assert.Len(t, docker.calls, publishAttempts)
		})

		t.Run("有無を確かめられなければ、付けずに失敗する", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{inspectErr: errDaemon}

			require.ErrorIs(t, newBuilder(t.TempDir(), docker).publish(t.Context(), r, false), errDaemon)
			assert.Len(t, docker.calls, 1)
		})
	})
}

func Test_builder_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るかを返す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(t.TempDir(), &fakeDocker{images: map[string]string{"a:1": ""}})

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
			require.ErrorContains(t, err, "Cannot connect")
		})
	})
}

func Test_isNoSuchImage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("大文字と小文字の違いを問わず、無いという文面を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isNoSuchImage("Error: No such image: a"))
			assert.True(t, isNoSuchImage("error: no such image: a"))
			assert.False(t, isNoSuchImage("Cannot connect to the Docker daemon"))
		})
	})
}

func Test_builder_built(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("プロジェクトと service の名前をつなぐ", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, goBuilt, newBuilder(t.TempDir(), &fakeDocker{}).built(runner{service: "go_runner"}))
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

			require.NoError(t, b.build(t.Context(), []runner{{service: "go_runner"}}, false))
			assert.Contains(t, log.String(), "組み立ての記録")
		})

		t.Run("clean なら、cache を使わず元のイメージも取り直す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{}

			require.NoError(t, newBuilder(t.TempDir(), docker).build(t.Context(), []runner{{service: "go_runner"}}, true))
			require.Len(t, docker.builds(), 1)
			assert.Contains(t, docker.builds()[0], "build --no-cache --pull go_runner")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み立ての失敗を返す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{onBuild: func() error { return errBuild }}

			require.ErrorIs(t, newBuilder(t.TempDir(), docker).build(t.Context(), []runner{{service: "go_runner"}}, false), errBuild)
		})
	})
}

func Test_builder_buildEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("token が無ければ gh から借りる", func(t *testing.T) {
			t.Parallel()

			got := newBuilder(t.TempDir(), &fakeDocker{token: "borrowed"}).buildEnv(t.Context())

			assert.Equal(t, []string{noCompatibility, noPlatform, "GITHUB_TOKEN=borrowed"}, got)
		})

		t.Run("token が在れば gh を呼ばない", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{token: "borrowed"}
			b := newBuilder(t.TempDir(), docker)
			b.getenv = func(name string) string { return map[string]string{tokenVariable: "own"}[name] }

			assert.Equal(t, []string{noCompatibility, noPlatform}, b.buildEnv(t.Context()))
			assert.Empty(t, docker.calls)
		})

		t.Run("タグを決めた platform を渡す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(t.TempDir(), &fakeDocker{})
			b.getenv = func(name string) string { return map[string]string{platformVariable: "linux/amd64"}[name] }

			assert.Equal(t, []string{noCompatibility, "DOCKER_DEFAULT_PLATFORM=linux/amd64"}, b.buildEnv(t.Context()))
		})

		t.Run("借りられなければ、token なしで組む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{noCompatibility, noPlatform}, newBuilder(t.TempDir(), &fakeDocker{}).buildEnv(t.Context()))
		})

		t.Run("gh が空を返せば、token なしで組む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{noCompatibility, noPlatform}, newBuilder(t.TempDir(), &fakeDocker{token: "\n"}).buildEnv(t.Context()))
		})
	})
}

func Test_builder_cleanup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("組み立ての名前だけを外す", func(t *testing.T) {
			t.Parallel()

			docker := &fakeDocker{images: map[string]string{goBuilt: "", "a:1": ""}}

			newBuilder(t.TempDir(), docker).cleanup(t.Context(), []runner{{service: "go_runner", image: "a:1"}})

			assert.Equal(t, map[string]string{"a:1": ""}, docker.images)
		})

		t.Run("外せなければ、残った名前を知らせる", func(t *testing.T) {
			t.Parallel()

			var log bytes.Buffer
			b := newBuilder(t.TempDir(), &fakeDocker{images: map[string]string{goBuilt: ""}, removeErr: errRemove})
			b.log = &log

			b.cleanup(t.Context(), []runner{{service: "go_runner"}})

			assert.Contains(t, log.String(), goBuilt)
		})

		t.Run("初めから無ければ、何も知らせない", func(t *testing.T) {
			t.Parallel()

			var log bytes.Buffer
			b := newBuilder(t.TempDir(), &fakeDocker{})
			b.log = &log

			b.cleanup(t.Context(), []runner{{service: "go_runner"}})

			assert.Empty(t, log.String())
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

		t.Run("足した環境変数は、いまの同じ名前の値に勝つ", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			require.NoError(t, execute(t.Context(), &stdout, io.Discard, []string{"PATH=/added"}, "/bin/sh", "-c", `echo "$PATH"`))
			assert.Equal(t, "/added\n", stdout.String())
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

// Package main は、ツールランナーの Docker イメージを、入力の中身から決めた名前で用意する道具です。
//
//	tool-image <service>...              無いイメージだけを組み、タグを標準出力に書く
//	tool-image -build [-clean] <service>...  在っても組み直す。-clean は cache を使わない
//	tool-image -check                    入力を読み取れることだけを確かめる
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

const (
	tagVariable      = "TOOL_IMAGE_TAG"
	platformVariable = "DOCKER_DEFAULT_PLATFORM"
	tokenVariable    = "GITHUB_TOKEN" //nolint:gosec // 環境変数の名前で、値ではない
	repositoryPrefix = "localhost/gobp-tools/"
)

var (
	errUsage          = xerrors.New("使い方: tool-image [-build [-clean]] <service>... | tool-image -check")
	errUnknownService = xerrors.New(overridePath + " に無い service です")
	errInputsChanged  = xerrors.New("組む間に入力のファイルが変わりました。もう一度実行してください")
)

// command は、コマンドを動かします。env は、いまの環境変数に足すものです。
type command func(ctx context.Context, stdout, stderr io.Writer, env []string, name string, args ...string) error

type builder struct {
	root   string
	getenv func(string) string
	run    command
	log    io.Writer
}

type options struct {
	build, clean, check bool
	services            []string
}

// main は 1:1 テスト規約の対象外で分岐を検査できないため、判断は run に置きます。
func main() {
	log.SetFlags(0)

	b := builder{root: ".", getenv: os.Getenv, run: execute, log: os.Stderr}
	if err := run(context.Background(), os.Args[1:], os.Stdout, b); err != nil {
		log.Fatalf("❌ %v", err)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer, b builder) error {
	opts, err := parseArgs(args)
	if err != nil {
		return err
	}

	tag, err := b.key()
	if err != nil {
		return err
	}

	if opts.check {
		_, err := fmt.Fprintln(stdout, "✅ ツールランナーのイメージの入力を、すべて読み取れます。")

		return xerrors.Wrap(err, "結果を書けません")
	}

	images, err := b.images(opts.services, tag)
	if err != nil {
		return err
	}

	for i, service := range opts.services {
		if err := b.prepare(ctx, service, images[i], tag, opts); err != nil {
			return err
		}
	}

	_, err = fmt.Fprintln(stdout, tag)

	return xerrors.Wrap(err, "タグを書けません")
}

func parseArgs(args []string) (options, error) {
	var opts options

	fs := flag.NewFlagSet("tool-image", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&opts.build, "build", false, "")
	fs.BoolVar(&opts.clean, "clean", false, "")
	fs.BoolVar(&opts.check, "check", false, "")

	if err := fs.Parse(args); err != nil {
		return options{}, xerrors.Wrap(errUsage, err.Error())
	}

	opts.services = fs.Args()

	if opts.check == (len(opts.services) > 0) || opts.check && opts.build || opts.clean && !opts.build {
		return options{}, errUsage
	}

	return opts, nil
}

func (b builder) key() (string, error) {
	return imageKey(b.root, b.getenv(platformVariable))
}

// images は、service ごとのイメージの名前を、重ねる compose のファイルから読みます。
func (b builder) images(services []string, tag string) ([]string, error) {
	content, _, err := readInput(b.root, overridePath)
	if err != nil {
		return nil, err
	}

	var file struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &file); err != nil {
		return nil, xerrors.Wrap(err, overridePath+" を読めません")
	}

	images := make([]string, 0, len(services))

	for _, service := range services {
		repository, _, ok := strings.Cut(file.Services[service].Image, ":${"+tagVariable)
		if !ok || !strings.HasPrefix(repository, repositoryPrefix) {
			return nil, xerrors.Wrap(errUnknownService, service)
		}

		images = append(images, repository+":"+tag)
	}

	return images, nil
}

// prepare は、image が無ければ組みます。opts.build なら、在っても組み直します。
func (b builder) prepare(ctx context.Context, service, image, tag string, opts options) error {
	if !opts.build {
		found, err := b.exists(ctx, image)
		if found || err != nil {
			return err
		}
	}

	if err := b.build(ctx, service, tag, opts.clean); err != nil {
		// 無かった名前を別の窓が同時に組むと、後の側が失敗する。組み直しの指定では、前からの同じ名前と見分けられない。
		found, existsErr := b.exists(ctx, image)
		if opts.build || existsErr != nil || !found {
			return err
		}
	}

	after, err := b.key()
	if err != nil {
		return b.discard(ctx, image, err)
	}

	if after != tag {
		return b.discard(ctx, image, errInputsChanged)
	}

	return nil
}

func (b builder) exists(ctx context.Context, image string) (bool, error) {
	var stderr bytes.Buffer

	err := b.run(ctx, io.Discard, &stderr, nil, "docker", "image", "inspect", image)
	if err == nil {
		return true, nil
	}

	message := strings.TrimSpace(stderr.String())
	if strings.Contains(strings.ToLower(message), "no such image") {
		return false, nil
	}

	return false, xerrors.Wrap(err, "イメージの有無を確かめられません: "+message)
}

func (b builder) build(ctx context.Context, service, tag string, clean bool) error {
	args := []string{"compose", "-f", composePath, "-f", overridePath, "build"}
	if clean {
		args = append(args, "--no-cache", "--pull")
	}

	err := b.run(ctx, b.log, b.log, b.buildEnv(ctx, tag), "docker", append(args, service)...)

	return xerrors.Wrap(err, service+" のイメージを組めません")
}

// buildEnv は、組むときの環境変数を返します。GitHub の token が無ければ、gh から借ります。
// 借りられなくても、認証なしで組めます。
func (b builder) buildEnv(ctx context.Context, tag string) []string {
	env := []string{tagVariable + "=" + tag}
	if b.getenv(tokenVariable) != "" {
		return env
	}

	var token bytes.Buffer
	if err := b.run(ctx, &token, io.Discard, nil, "gh", "auth", "token"); err != nil {
		return env
	}

	return append(env, tokenVariable+"="+strings.TrimSpace(token.String()))
}

// discard は、中身が名前と合わないイメージの名前を外し、cause を返します。
func (b builder) discard(ctx context.Context, image string, cause error) error {
	if err := b.run(ctx, io.Discard, b.log, nil, "docker", "image", "rm", image); err != nil {
		return xerrors.Join(cause, xerrors.Wrap(err, "名前を外せません。手で外してください: "+image))
	}

	return cause
}

func execute(ctx context.Context, stdout, stderr io.Writer, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 引数は、固定の文字列と compose のファイルの service だけ
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	return xerrors.Wrap(cmd.Run(), name)
}

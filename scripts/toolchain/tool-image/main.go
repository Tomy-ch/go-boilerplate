// Package main は、ツールランナーの Docker イメージを、入力の中身から決めた名前で用意する道具です。
//
//	tool-image <service>...              無いイメージだけを組み、タグを標準出力に書く
//	tool-image -build [-clean] <service>...  在っても組み直す。-clean は cache を使わない
//	tool-image -check                    入力を読み取れることだけを確かめる
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

const (
	platformVariable = "DOCKER_DEFAULT_PLATFORM"
	tokenVariable    = "GITHUB_TOKEN" //nolint:gosec // 環境変数の名前で、値ではない
	projectPrefix    = "gobp-tools-build-"

	publishAttempts = 5
)

var (
	errUsage          = xerrors.New("使い方: tool-image [-build [-clean]] <service>... | tool-image -check")
	errUnknownService = xerrors.New(overridePath + " に無い service です")
	errInputsChanged  = xerrors.New("組む間に入力のファイルが変わりました。もう一度実行してください")
	errDocuments      = xerrors.New("YAML の文書は 1 つだけにしてください")

	localImage = regexp.MustCompile(`^(localhost/gobp-tools/\w+):\$\{TOOL_IMAGE_TAG:\?[^${}]+\}$`)
)

// command は、コマンドを動かします。env は、いまの環境変数に足すものです。
type command func(ctx context.Context, stdout, stderr io.Writer, env []string, name string, args ...string) error

// builder の project は、組み立てだけに使う compose のプロジェクトの名前です。ほかの組み立てと重ならない値にします。
type builder struct {
	root    string
	project string
	getenv  func(string) string
	run     command
	log     io.Writer
}

// runner の image は、全部の worktree が使う名前です。
type runner struct {
	service, image string
}

type options struct {
	build, clean, check bool
	services            []string
}

func main() {
	log.SetFlags(0)

	b := builder{root: ".", project: projectPrefix + strings.ToLower(rand.Text()), getenv: os.Getenv, run: execute, log: os.Stderr}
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

	runners, err := b.runners(opts.services, tag)
	if err != nil {
		return err
	}

	if !opts.build {
		if runners, err = b.missing(ctx, runners); err != nil {
			return err
		}
	}

	if len(runners) > 0 {
		if err := b.prepare(ctx, runners, tag, opts); err != nil {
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

// runners は、service のイメージの名前を、重ねる compose のファイルから読みます。
func (b builder) runners(services []string, tag string) ([]runner, error) {
	content, _, err := readInput(b.root, overridePath)
	if err != nil {
		return nil, err
	}

	var file struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := decodeDocument(content, &file); err != nil {
		return nil, xerrors.Wrap(err, overridePath+" を読めません")
	}

	runners := make([]runner, 0, len(services))

	for _, service := range services {
		match := localImage.FindStringSubmatch(file.Services[service].Image)
		if match == nil {
			return nil, xerrors.Wrap(errUnknownService, service)
		}

		runners = append(runners, runner{service: service, image: match[1] + ":" + tag})
	}

	return runners, nil
}

// decodeDocument は、文書が 1 つだけの YAML を読みます。compose は後の文書も重ねるので、黙って捨てません。
func decodeDocument(content []byte, out any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	if err := decoder.Decode(out); err != nil {
		return xerrors.Wrap(err, "YAML として読めません")
	}

	if err := decoder.Decode(new(yaml.Node)); !xerrors.Is(err, io.EOF) {
		return errDocuments
	}

	return nil
}

func (b builder) missing(ctx context.Context, runners []runner) ([]runner, error) {
	var missing []runner

	for _, r := range runners {
		found, err := b.exists(ctx, r.image)
		if err != nil {
			return nil, err
		}

		if !found {
			missing = append(missing, r)
		}
	}

	return missing, nil
}

// prepare は、runners のイメージを組みます。ほかの worktree が使う名前は、組む間に入力が変わらなかったと
// 確かめてから付けます。
func (b builder) prepare(ctx context.Context, runners []runner, tag string, opts options) error {
	defer b.cleanup(ctx, runners)

	if err := b.build(ctx, runners, opts.clean); err != nil {
		return err
	}

	after, err := b.key()
	if err != nil {
		return err
	}

	if after != tag {
		return errInputsChanged
	}

	for _, r := range runners {
		if err := b.publish(ctx, r, opts.build); err != nil {
			return err
		}
	}

	return nil
}

// publish は、組んだイメージに、ほかの worktree が使う名前を付けます。replace でなければ、在る名前は置き換えません。
//
// docker は在る名前を消してから付け直すので、同時に付けると片方が失敗します。その場合は、やり直します。
func (b builder) publish(ctx context.Context, r runner, replace bool) error {
	var failure error

	for range publishAttempts {
		if !replace {
			found, err := b.exists(ctx, r.image)
			if found || err != nil {
				return err
			}
		}

		var stderr bytes.Buffer

		err := b.run(ctx, io.Discard, &stderr, nil, "docker", "image", "tag", b.built(r), r.image)
		if err == nil {
			return nil
		}

		failure = xerrors.Wrap(err, "イメージに名前を付けられません: "+strings.TrimSpace(stderr.String()))
	}

	return failure
}

func (b builder) exists(ctx context.Context, image string) (bool, error) {
	var stderr bytes.Buffer

	err := b.run(ctx, io.Discard, &stderr, nil, "docker", "image", "inspect", image)
	if err == nil {
		return true, nil
	}

	if isNoSuchImage(stderr.String()) {
		return false, nil
	}

	return false, xerrors.Wrap(err, "イメージの有無を確かめられません: "+strings.TrimSpace(stderr.String()))
}

func isNoSuchImage(message string) bool {
	return strings.Contains(strings.ToLower(message), "no such image")
}

// built は、組んだ直後のイメージの名前です。image の無い service に compose が付ける名前と同じです。
func (b builder) built(r runner) string {
	return b.project + "-" + r.service
}

// build は、image を決めない docker-compose.yaml だけで組みます。
func (b builder) build(ctx context.Context, runners []runner, clean bool) error {
	args := []string{"compose", "-p", b.project, "-f", composePath, "build"}
	if clean {
		args = append(args, "--no-cache", "--pull")
	}

	for _, r := range runners {
		args = append(args, r.service)
	}

	return xerrors.Wrap(b.run(ctx, b.log, b.log, b.buildEnv(ctx), "docker", args...), "イメージを組めません")
}

// buildEnv は、組むときに足す環境変数を返します。GitHub の token が無ければ、gh から借ります。
// 借りられなくても、認証なしで組めます。互換モードを切るのは、compose が付ける名前を built に合わせるためです。
func (b builder) buildEnv(ctx context.Context) []string {
	env := []string{"COMPOSE_COMPATIBILITY=false"}
	if b.getenv(tokenVariable) != "" {
		return env
	}

	var token bytes.Buffer
	if err := b.run(ctx, &token, io.Discard, nil, "gh", "auth", "token"); err != nil {
		return env
	}

	borrowed := strings.TrimSpace(token.String())
	if borrowed == "" {
		return env
	}

	return append(env, tokenVariable+"="+borrowed)
}

// cleanup は、組んだ直後の名前を外します。残っても誰も使わない名前なので、外せないことは知らせるだけにします。
func (b builder) cleanup(ctx context.Context, runners []runner) {
	for _, r := range runners {
		var stderr bytes.Buffer

		err := b.run(ctx, io.Discard, &stderr, nil, "docker", "image", "rm", b.built(r))
		if err != nil && !isNoSuchImage(stderr.String()) {
			_, _ = fmt.Fprintf(b.log, "⚠️ 組み立てに使った名前が残りました。手で外してください: %s\n", b.built(r))
		}
	}
}

func execute(ctx context.Context, stdout, stderr io.Writer, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 引数は、固定の文字列と compose のファイルの service だけ
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	return xerrors.Wrap(cmd.Run(), name)
}

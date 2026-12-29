// Package main は、生成物の検査が見つけた差分の原因を推し量り、PR に載せる本文を作るツール。
//
// 検査の合否は決めない。差分の有無は workflow が先に確かめる。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strings"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

const fileMode = 0o600

var (
	errNoOut = xerrors.New("-out に本文の書き出し先を指定してください")
	errNoEnv = xerrors.New("環境変数が必要です")

	errPattern = xerrors.New("正規表現として読めません")
	errDrift   = xerrors.New("作り直した差分を読めません")
	errChanged = xerrors.New("PR の差分を読めません")
)

type rules struct {
	label      string
	sourceName string
	command    string
	note       string

	source    *regexp.Regexp
	generated *regexp.Regexp // source にも当たるパスは、こちらと generator を優先する
	generator *regexp.Regexp
}

type drift struct {
	status string
	path   string
}

func main() {
	log.SetFlags(0)

	if err := run(context.Background(), exec.OS{}, os.Getenv, os.Args[1:], os.Stdout); err != nil {
		log.Fatalf("✘ gen-diff-report: %v", err)
	}
}

func run(ctx context.Context, git exec.Runner, getenv func(string) string, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("gen-diff-report", flag.ContinueOnError)
	out := flags.String("out", "", "本文の書き出し先")

	if err := flags.Parse(args); err != nil {
		return xerrors.Wrap(err, "引数を読めません")
	}

	if *out == "" {
		return errNoOut
	}

	want, err := readRules(getenv)
	if err != nil {
		return err
	}

	drifted, err := readDrift(ctx, git)
	if err != nil {
		return err
	}

	why := causeOutside

	if len(drifted) > 0 {
		changed, err := readChanged(ctx, git, getenv("BASE_SHA"), getenv("HEAD_SHA"))
		if err != nil {
			why = causeUnknown

			if _, err := fmt.Fprintf(
				stdout,
				"::warning::could not read what this PR changed; the cause is reported as unknown: %q\n",
				err.Error(),
			); err != nil {
				return xerrors.Wrap(err, "警告を書き出せません")
			}
		} else {
			why = classify(want, changed, drifted)
		}
	}

	title, body := describe(want, why, drifted)

	if err := os.WriteFile(*out, []byte(body), fileMode); err != nil {
		return xerrors.Wrap(err, "本文を書き出せません")
	}

	return appendTitle(getenv("GITHUB_OUTPUT"), title)
}

func readRules(getenv func(string) string) (rules, error) {
	want := rules{label: getenv("LABEL"), sourceName: getenv("SOURCE_NAME"), command: getenv("COMMAND"), note: getenv("NOTE")}

	for name, value := range map[string]string{"LABEL": want.label, "SOURCE_NAME": want.sourceName, "COMMAND": want.command} {
		if value == "" {
			return rules{}, xerrors.Wrap(errNoEnv, name)
		}
	}

	for name, target := range map[string]**regexp.Regexp{"SOURCE": &want.source, "GENERATED": &want.generated, "GENERATOR": &want.generator} {
		value := getenv(name)
		if value == "" {
			return rules{}, xerrors.Wrap(errNoEnv, name)
		}

		compiled, err := regexp.Compile(value)
		if err != nil {
			return rules{}, xerrors.Wrap(errPattern, name)
		}

		*target = compiled
	}

	return want, nil
}

// readDrift は、作り直した後に index へ載せた差分を返す。
func readDrift(ctx context.Context, git exec.Runner) ([]drift, error) {
	listed, err := git.Output(ctx, "", nil, "git", []string{"diff", "--cached", "--name-status", "--no-renames", "-z"})
	if err != nil {
		return nil, xerrors.Join(errDrift, err)
	}

	var found []drift

	fields := splitNull(listed)
	for i := 0; i+1 < len(fields); i += 2 {
		found = append(found, drift{status: fields[i], path: fields[i+1]})
	}

	return found, nil
}

// readChanged は、枝を切った後に PR が変えたパスを返す。
func readChanged(ctx context.Context, git exec.Runner, base, head string) ([]string, error) {
	if base == "" || head == "" {
		return nil, xerrors.Wrap(errNoEnv, "BASE_SHA、HEAD_SHA")
	}

	listed, err := git.Output(ctx, "", nil, "git", []string{"diff", "--name-only", "--no-renames", "-z", base + "..." + head, "--"})
	if err != nil {
		return nil, xerrors.Join(errChanged, err)
	}

	return splitNull(listed), nil
}

func splitNull(output []byte) []string {
	return strings.FieldsFunc(string(output), func(r rune) bool { return r == 0 })
}

func appendTitle(name, title string) error {
	if name == "" {
		return xerrors.Wrap(errNoEnv, "GITHUB_OUTPUT")
	}

	file, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, fileMode) //nolint:gosec // runner が渡す出力のファイル
	if err != nil {
		return xerrors.Wrap(err, "見出しを渡せません")
	}

	_, err = fmt.Fprintf(file, "title=%s\n", title)

	return xerrors.Wrap(xerrors.Join(err, file.Close()), "見出しを渡せません")
}

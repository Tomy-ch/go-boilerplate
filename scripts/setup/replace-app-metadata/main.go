// Package main は、env、OpenAPI、Copilot の指示書のアプリ名とタイトルを置き換える。
package main

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/textline"
)

const (
	envDir      = "env"
	openapiFile = "openapi/openapi.yaml"
	copilotFile = ".github/copilot-instructions.md"
)

var errRequired = xerrors.New("--app-name、--openapi-title、--copilot-title をすべて指定してください")

type metadata struct {
	appName      string
	openapiTitle string
	copilotTitle string
}

type edit struct {
	file   string
	prefix string
	line   string
}

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	var given metadata

	flags, dryRun := cliargs.New("replace-app-metadata", stderr)
	flags.StringVar(&given.appName, "app-name", "", "アプリケーション名（env の APP_NAME に反映）")
	flags.StringVar(&given.openapiTitle, "openapi-title", "", "OpenAPI 仕様の title")
	flags.StringVar(&given.copilotTitle, "copilot-title", "", "Copilot 指示書の先頭見出し")

	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	if given.appName == "" || given.openapiTitle == "" || given.copilotTitle == "" {
		return errRequired
	}

	report, err := replace(root, given, *dryRun)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

func replace(root string, given metadata, dryRun bool) (string, error) {
	edits, err := plan(root, given)
	if err != nil {
		return "", err
	}

	var changed []string

	for _, e := range edits {
		updated, err := files.Update(root, e.file, func(content string) (string, error) {
			replaced, _ := textline.Replace(content, textline.Line{Prefix: e.prefix, Text: e.line})

			return replaced, nil
		}, dryRun)
		if err != nil {
			return "", err
		}

		if updated {
			changed = append(changed, e.file)
		}
	}

	if len(changed) == 0 {
		return "変更対象は見つかりませんでした。\n", nil
	}

	label := "置換完了"
	if dryRun {
		label = "ドライラン"
	}

	return fmt.Sprintf("%s: %dファイル\n- %s\n\n注意: OpenAPI の生成物を更新するには make gen-api を実行してください。\n",
		label, len(changed), strings.Join(changed, "\n- ")), nil
}

func plan(root string, given metadata) ([]edit, error) {
	if _, err := os.Stat(filepath.Join(root, envDir)); err != nil {
		return nil, xerrors.Wrap(err, envDir+" を開けません")
	}

	envs, err := files.List(root, func(rel string) bool { return rel != envDir }, isEnvFile)
	if err != nil {
		return nil, err
	}

	edits := make([]edit, 0, len(envs)+2) //nolint:mnd // OpenAPI と Copilot の指示書
	for _, env := range envs {
		edits = append(edits, edit{file: env, prefix: "APP_NAME=", line: "APP_NAME=" + given.appName})
	}

	return append(edits,
		edit{file: openapiFile, prefix: "  title: ", line: "  title: " + given.openapiTitle},
		edit{file: copilotFile, prefix: "# ", line: "# " + given.copilotTitle},
	), nil
}

func isEnvFile(rel string) bool {
	return path.Dir(rel) == envDir && strings.HasPrefix(path.Base(rel), ".env")
}

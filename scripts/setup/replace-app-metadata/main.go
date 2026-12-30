// Package main は、env、OpenAPI、Copilot の指示書のアプリ名とタイトルを置き換える。
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/appmetadata"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/textline"
)

var errRequired = xerrors.New("--app-name、--openapi-title、--copilot-title をすべて指定してください")

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	var given appmetadata.Values

	flags, dryRun := cliargs.New("replace-app-metadata", stderr)
	flags.StringVar(&given.AppName, "app-name", "", "アプリケーション名（env の APP_NAME に反映）")
	flags.StringVar(&given.OpenAPITitle, "openapi-title", "", "OpenAPI 仕様の title")
	flags.StringVar(&given.CopilotTitle, "copilot-title", "", "Copilot 指示書の先頭見出し")

	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	if given.AppName == "" || given.OpenAPITitle == "" || given.CopilotTitle == "" {
		return errRequired
	}

	report, err := replace(root, given, *dryRun)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

func replace(root string, given appmetadata.Values, dryRun bool) (string, error) {
	fields, err := appmetadata.Fields(root, given)
	if err != nil {
		return "", err
	}

	var changed []string

	for _, field := range fields {
		updated, err := files.Update(root, field.File, func(content string) (string, error) {
			replaced, _ := textline.Replace(content, field.Line)

			return replaced, nil
		}, dryRun)
		if err != nil {
			return "", err
		}

		if updated {
			changed = append(changed, field.File)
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

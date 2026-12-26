// Package main は、LICENSE の著作権表示の年と権利者を置き換える。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/textline"
	"go-boilerplate/scripts/setup/lib/validate"
)

const (
	licenseFile = "LICENSE"
	prefix      = "Copyright (c) "
)

var (
	errRequired = xerrors.New("--holder を指定してください")
	errNoNotice = xerrors.New("著作権表示が見つかりませんでした")
)

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New("replace-license-copyright", stderr)
	holder := flags.String("holder", "", "著作権者名")
	year := flags.String("year", strconv.Itoa(time.Now().Year()), "著作権表示の年")

	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	if *holder == "" {
		return errRequired
	}

	if err := validate.Year(*year); err != nil {
		return err
	}

	report, err := replace(root, prefix+*year+" "+*holder, *dryRun)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

func replace(root, notice string, dryRun bool) (string, error) {
	if _, err := os.Stat(filepath.Join(root, licenseFile)); err != nil {
		return "", xerrors.Wrap(err, licenseFile+" を開けません")
	}

	changed, err := files.Update(root, licenseFile, func(content string) (string, error) {
		updated, found := textline.Replace(content, textline.Line{Prefix: prefix, Text: notice})
		if !found {
			return "", errNoNotice
		}

		return updated, nil
	}, dryRun)
	if err != nil {
		return "", err
	}

	if !changed {
		return "既に最新のため変更はありません。\n", nil
	}

	label := "置換完了"
	if dryRun {
		label = "ドライラン"
	}

	return fmt.Sprintf("%s: %s\n- %s\n", label, licenseFile, notice), nil
}

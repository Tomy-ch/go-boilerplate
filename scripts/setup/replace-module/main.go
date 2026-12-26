// Package main は、Go のモジュール名をリポジトリ全体で置き換える。
package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/replace-module/moduletarget"
)

const usage = `使い方: replace-module [--dry-run] <旧モジュール名> <新モジュール名>

モジュール名は example-api のような単純なプロジェクト名を想定しています。
docs 配下、scripts/setup の Go 以外、生成物は対象外です（GORM の DAO は置換します）。
生成物は置換の後に make gen-api と make gen-sqlc で作り直してください。
`

var (
	errName      = xerrors.New("モジュール名は example-api のような単純なプロジェクト名で指定してください")
	errSame      = xerrors.New("旧モジュール名と新モジュール名が同一です")
	errOverlap   = xerrors.New("旧モジュール名を含む名前は使えません")
	simpleModule = regexp.MustCompile(`^[0-9A-Za-z_][0-9A-Za-z_.-]*$`)
)

type names struct {
	from string
	to   string
}

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New("replace-module", stderr)
	flags.Usage = func() {
		_, _ = io.WriteString(stderr, usage)
		flags.PrintDefaults()
	}

	values, err := cliargs.Parse(flags, args, 2) //nolint:mnd // 旧と新
	if err != nil {
		return err
	}

	given := names{from: values[0], to: values[1]}
	if err := checkNames(given); err != nil {
		return err
	}

	// 途中で止まると、道具の import と go.mod の名前がずれてビルドできなくなるので、書く前に全部を下見する。
	report, err := replace(root, given, true)
	if err == nil && !*dryRun {
		report, err = replace(root, given, false)
	}

	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

func checkNames(given names) error {
	switch {
	case !simpleModule.MatchString(given.from):
		return xerrors.Wrap(errName, fmt.Sprintf("旧モジュール名 %q", given.from))
	case !simpleModule.MatchString(given.to):
		return xerrors.Wrap(errName, fmt.Sprintf("新モジュール名 %q", given.to))
	case given.from == given.to:
		return errSame
	case strings.Contains(given.to, given.from):
		return xerrors.Wrap(errOverlap, fmt.Sprintf(
			"新モジュール名 %s は旧モジュール名 %s を含みます。もう一度実行すると名前が重なって増え、置換し残しとも区別できません。"+
				"example-api や my-service のような名前を指定してください", given.to, given.from,
		))
	default:
		return nil
	}
}

func replace(root string, given names, dryRun bool) (string, error) {
	targets, err := moduletarget.List(root)
	if err != nil {
		return "", err
	}

	// 途中で失敗しても、もう一度走らせて続きから直せるように、この道具のビルドに要るものを最後に書き換える。
	slices.SortStableFunc(targets, func(a, b string) int { return cmp.Compare(buildOrder(a), buildOrder(b)) })

	var details strings.Builder

	changed, total := 0, 0

	for _, rel := range targets {
		count := 0

		updated, err := files.Update(root, rel, func(content string) (string, error) {
			count = strings.Count(content, given.from)

			return strings.ReplaceAll(content, given.from, given.to), nil
		}, dryRun)
		if err != nil {
			return "", err
		}

		if updated {
			changed++
			total += count

			fmt.Fprintf(&details, "- %s (%d箇所)\n", rel, count)
		}
	}

	if changed == 0 {
		return "置換対象は見つかりませんでした。\n", nil
	}

	label := "置換完了"
	if dryRun {
		label = "Dry Run"
	}

	return fmt.Sprintf("%s: %dファイル / %d箇所\n", label, changed, total) + details.String(), nil
}

func buildOrder(rel string) int {
	switch {
	case rel == "go.mod":
		return 2 //nolint:mnd // 最後
	case strings.HasPrefix(rel, "scripts/"):
		return 1
	default:
		return 0
	}
}

// Package main は、.github/CODEOWNERS の全部のルールの所有者を置き換える。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/space"
	"go-boilerplate/scripts/setup/lib/validate"
)

const codeownersFile = ".github/CODEOWNERS"

// 所有者の形をした語だけを所有者の欄とみなす。空白だけで切ると、空白をエスケープしたパターン（`foo\ bar @o`）や、
// 複数の語の見出し（`[My Team]`）を途中で切る。
const ownerToken = `(?:@[^#` + space.Chars + `]+|[^@#` + space.Chars + `]+@[^#` + space.Chars + `]+)`

var (
	ruleLine = regexp.MustCompile(`^([^` + space.Chars + `]+[ \t]+)` + ownerToken + `(?:[ \t]+` + ownerToken + `)*` +
		`([ \t]*#[^\n\r\x{2028}\x{2029}]*)?[ \t]*$`)
	errNoRules = xerrors.New("所有者を持つルール行が見つかりませんでした")
)

type update struct {
	content string
	skipped []string
}

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New("replace-codeowners", stderr)
	given := flags.String("owners", "", "所有者（空白区切りで複数指定可。例: '@example-org/tech-leads @example-org/security'）")

	if _, err := cliargs.Parse(flags, args, 0); err != nil {
		return err
	}

	owners := strings.FieldsFunc(*given, space.Is)
	if err := validate.CodeOwners(owners); err != nil {
		return err
	}

	report, err := replace(root, strings.Join(owners, " "), *dryRun)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

func replace(root, owners string, dryRun bool) (string, error) {
	if _, err := os.Stat(filepath.Join(root, codeownersFile)); err != nil {
		return "", xerrors.Wrap(err, codeownersFile+" を開けません")
	}

	var skipped []string

	changed, err := files.Update(root, codeownersFile, func(content string) (string, error) {
		result, err := replaceOwners(content, owners)
		skipped = result.skipped

		return result.content, err
	}, dryRun)
	if err != nil {
		return "", err
	}

	var report strings.Builder

	if len(skipped) > 0 {
		fmt.Fprintf(&report, "⚠ 所有者を判定できず未置換の行: %s（手で確認してください）\n", strings.Join(skipped, ", "))
	}

	if !changed {
		report.WriteString("既に指定の所有者のため変更はありません。\n")

		return report.String(), nil
	}

	label := "置換完了"
	if dryRun {
		label = "ドライラン"
	}

	fmt.Fprintf(&report, "%s: %s\n- 所有者: %s\n\n", label, codeownersFile, owners)
	report.WriteString("注意: 実際にレビューを必須化するにはブランチ保護の「Require review from Code Owners」が別途必要です。\n" +
		"また GitHub 上で解決できない所有者（組織そのもの・存在しない team・未検証メール）は黙って無視されます。\n")

	return report.String(), nil
}

// replaceOwners は、全部のルールの所有者の欄を owners に置き換える。コメントの行と、所有者を持たない行
// （継承の打ち消し）は変えない。所有者を見分けられない行は、変えずに行番号（1 始まり）を返す。
func replaceOwners(content, owners string) (update, error) {
	lines := strings.Split(content, "\n")
	replaced := false

	var skipped []string

	for i, raw := range lines {
		line, cr := strings.CutSuffix(raw, "\r")
		if !hasOwnerField(line) {
			continue
		}

		matched := ruleLine.FindStringSubmatch(line)
		if matched == nil {
			skipped = append(skipped, strconv.Itoa(i+1))

			continue
		}

		replaced = true
		lines[i] = matched[1] + owners + matched[2]

		if cr {
			lines[i] += "\r"
		}
	}

	if !replaced {
		return update{}, errNoRules
	}

	return update{content: strings.Join(lines, "\n"), skipped: skipped}, nil
}

func hasOwnerField(line string) bool {
	trimmed := space.Trim(line)

	return !strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") && strings.ContainsAny(trimmed, " \t")
}

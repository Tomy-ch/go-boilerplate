// Package main は、README、OpenAPI、SonarQube の設定が持つ GitHub のリポジトリの参照を置き換える。
package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/space"
	"go-boilerplate/scripts/setup/lib/textline"
	"go-boilerplate/scripts/setup/lib/validate"
)

const (
	openapiFile = "openapi/openapi.yaml"
	sonarFile   = "sonar-project.properties"
)

var readmes = []string{
	"README.md",
	"README.ja.md", // doc-pair:line
}

var (
	goVersionBadge = regexp.MustCompile(`https://img\.shields\.io/github/go-mod/go-version/[^)` + space.Chars + `]+`)
	licenseBadge   = regexp.MustCompile(`https://img\.shields\.io/github/license/[^)` + space.Chars + `]+`)
	cloneURL       = regexp.MustCompile(`https://github\.com/[^/>` + space.Chars + `]+/[^/>` + space.Chars + `]+\.git`)
)

func main() {
	os.Exit(cliargs.Main(run, os.Args[1:], os.Stdout, os.Stderr))
}

func run(root string, args []string, stdout, stderr io.Writer) error {
	flags, dryRun := cliargs.New("replace-repository-reference", stderr)

	values, err := cliargs.Parse(flags, args, 1)
	if err != nil {
		return err
	}

	if err := validate.Repository(values[0]); err != nil {
		return err
	}

	report, err := replace(root, values[0], *dryRun)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, report)

	return xerrors.Wrap(err, "結果を書き出せません")
}

func replace(root, repository string, dryRun bool) (string, error) {
	var changed []string

	apply := func(file string, transform func(content, repository string) string) error {
		updated, err := files.Update(root, file, func(content string) (string, error) {
			return transform(content, repository), nil
		}, dryRun)
		if updated {
			changed = append(changed, file)
		}

		return err
	}

	for _, readme := range readmes {
		if err := apply(readme, replaceReadme); err != nil {
			return "", err
		}
	}

	if err := apply(openapiFile, replaceTermsOfService); err != nil {
		return "", err
	}

	if err := apply(sonarFile, replaceSonarProject); err != nil {
		return "", err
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

func replaceReadme(content, repository string) string {
	_, name, _ := strings.Cut(repository, "/")

	content, _ = textline.Replace(content, textline.Line{Prefix: "# ", Text: "# " + name})
	content = goVersionBadge.ReplaceAllLiteralString(content, "https://img.shields.io/github/go-mod/go-version/"+repository)
	content = licenseBadge.ReplaceAllLiteralString(content, "https://img.shields.io/github/license/"+repository)
	content = cloneURL.ReplaceAllLiteralString(content, "https://github.com/"+repository+".git")
	content, _ = textline.Replace(content, textline.Line{Prefix: "cd ", Text: "cd " + name})

	return content
}

func replaceTermsOfService(content, repository string) string {
	const prefix = "  termsOfService: https://github.com/"

	content, _ = textline.Replace(content, textline.Line{Prefix: prefix, Text: prefix + repository})

	return content
}

// SonarQube Cloud は、プロジェクトを `<owner>_<repo>`、組織を小文字の owner で見分ける。
func replaceSonarProject(content, repository string) string {
	owner, name, _ := strings.Cut(repository, "/")

	content, _ = textline.Replace(content, textline.Line{Prefix: "sonar.projectKey=", Text: "sonar.projectKey=" + owner + "_" + name})
	content, _ = textline.Replace(content, textline.Line{Prefix: "sonar.organization=", Text: "sonar.organization=" + strings.ToLower(owner)})
	content, _ = textline.Replace(content, textline.Line{Prefix: "sonar.projectName=", Text: "sonar.projectName=" + name})

	return content
}

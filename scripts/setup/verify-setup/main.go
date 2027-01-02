// Package main は、初期化が過不足なく終わったことを確かめ、通ったら初期化の道具と自分を消す。
package main

import (
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/appmetadata"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/markers"
	"go-boilerplate/scripts/setup/lib/textline"
	"go-boilerplate/scripts/setup/lib/workflowdecl"
	"go-boilerplate/scripts/setup/replace-module/moduletarget"
)

const (
	setupDir           = "scripts/setup"
	sharedDir          = "lib"
	selfDir            = "verify-setup"
	localizationMarker = "setup-localize"
	unreadable         = " を読めません"
	gateFile           = ".github/workflows/ci-gate.yaml"
	gateSwitch         = "READ_RESULTS"
)

var (
	localizationTools = []string{
		"replace-app-metadata",
		"replace-license-copyright",
		"replace-repository-reference",
		"replace-codeowners",
		// 自分が import するので、途中で失敗しても走らせ直せるように最後に置く。
		"replace-module",
	}

	// 道具を呼ぶ make ターゲットと CI の段、その説明、道具の実行ファイルの無視を持つファイル。
	declarationFiles = []string{
		".github/workflows/sample-removal-check.yaml",
		gateFile,
		".github/workflows/md-lint.yaml",
		".makefiles/github/operation/setup-repository.mk",
		".makefiles/setup/tools.mk",
		".makefiles/README.md",
		".makefiles/README.ja.md", // doc-pair:line
		"scripts/setup/README.md",
		"scripts/setup/README.ja.md", // doc-pair:line
		".gitignore",
	}

	// 初期化の道具を走らせる CI。残すと、消えた道具を呼び続けて赤くなる。
	// remove-boilerplate-identity も同じパスを消す。
	workflows = []string{".github/workflows/setup-scripts-check.yaml"}

	errIncomplete = xerrors.New("初期化の検証に失敗しました")
	errNoEnv      = xerrors.New("環境変数が必要です")
	errGateSwitch = xerrors.New("検査の結果を読まない設定が、印の無い行に残っています")
)

func main() {
	os.Exit(cliargs.Main(newTool(os.Getenv), os.Args[1:], os.Stdout, os.Stderr))
}

func newTool(getenv func(name string) string) cliargs.Tool {
	return func(root string, args []string, stdout, stderr io.Writer) error {
		flags, dryRun := cliargs.New(selfDir, stderr)
		if _, err := cliargs.Parse(flags, args, 0); err != nil {
			return err
		}

		want, err := expectedIdentity(getenv)
		if err != nil {
			return err
		}

		report, err := verify(root, want, *dryRun)
		if err != nil {
			return err
		}

		_, err = io.WriteString(stdout, report)

		return xerrors.Wrap(err, "結果を書き出せません")
	}
}

func expectedIdentity(getenv func(name string) string) (identity, error) {
	var missing []string

	lookup := func(name string) string {
		value := getenv(name)
		if value == "" {
			missing = append(missing, name)
		}

		return value
	}

	want := identity{
		module:     lookup("MODULE"),
		repository: lookup("REPOSITORY"),
		metadata: appmetadata.Values{
			AppName:      lookup("APP_NAME"),
			OpenAPITitle: lookup("OPENAPI_TITLE"),
			CopilotTitle: lookup("COPILOT_TITLE"),
		},
		holder: lookup("COPYRIGHT_HOLDER"),
		year:   lookup("COPYRIGHT_YEAR"),
		owners: lookup("CODE_OWNERS"),
	}

	if len(missing) > 0 {
		return identity{}, xerrors.Wrap(errNoEnv, strings.Join(missing, "、"))
	}

	return want, nil
}

func verify(root string, want identity, dryRun bool) (string, error) {
	got, err := readTree(root)
	if err != nil {
		return "", err
	}

	got.metadata, err = readMetadata(root, want.metadata)
	if err != nil {
		return "", err
	}

	if failures := findFailures(got, want); len(failures) > 0 {
		return "", xerrors.Wrap(errIncomplete, "\n  - "+strings.Join(failures, "\n  - ")+"\n")
	}

	if dryRun {
		return "✅ 初期化の完了を確認しました（dry-run のため、初期化ツールは消していません）。\n", nil
	}

	return retire(root)
}

func readTree(root string) (tree, error) {
	var got tree

	for name, content := range map[string]*string{
		"go.mod":               &got.goMod,
		"LICENSE":              &got.license,
		".github/CODEOWNERS":   &got.codeowners,
		"README.md":            &got.readme,
		"openapi/openapi.yaml": &got.openapi,
	} {
		read, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name))) //nolint:gosec // 上に並べた固定のパス
		if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
			return tree{}, xerrors.Wrap(err, name+unreadable)
		}

		*content = string(read)
	}

	targets, err := moduletarget.List(root)
	if err != nil {
		return tree{}, err
	}

	for _, rel := range targets {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // 走査で見つけたリポジトリ内のファイル
		if err != nil {
			return tree{}, xerrors.Wrap(err, rel+unreadable)
		}

		if strings.Contains(string(content), upstreamModule) {
			got.leftovers = append(got.leftovers, rel)
		}
	}

	return got, nil
}

func readMetadata(root string, want appmetadata.Values) ([]metadataLine, error) {
	fields, err := appmetadata.Fields(root, want)
	if err != nil {
		return nil, err
	}

	lines := make([]metadataLine, 0, len(fields))

	for _, field := range fields {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(field.File))) //nolint:gosec // 走査ルート配下のファイル
		if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
			return nil, xerrors.Wrap(err, field.File+unreadable)
		}

		got, found := textline.First(string(content), field.Line.Prefix)
		lines = append(lines, metadataLine{field: field, got: got, found: found})
	}

	return lines, nil
}

// retire は、宣言の行を落としてから道具を消す。make は起動のときに全部の makefile を読み込むので、
// 走っているレシピはこの書き換えの後も最後まで走る。
func retire(root string) (string, error) {
	hasBaseline, err := checkRetirable(root)
	if err != nil {
		return "", err
	}

	doomed, err := retiredPaths(root)
	if err != nil {
		return "", err
	}

	var report strings.Builder

	report.WriteString("🧹 初期化ツールの宣言を除去しました。\n")

	if err := stripDeclarations(root, &report, false); err != nil {
		return "", err
	}

	dropped, err := workflowdecl.Drop(root, workflows, false)
	if err != nil {
		return "", err
	}

	for _, rel := range dropped {
		fmt.Fprintf(&report, "  %s（消した workflow の宣言）\n", rel)
	}

	if hasBaseline {
		if err := rewriteBaseline(root, doomed); err != nil {
			return "", err
		}
	}

	if _, err := files.Remove(root, doomed, false); err != nil {
		return "", err
	}

	report.WriteString("✅ 初期化の完了を確認し、初期化ツールも撤去しました。\n")

	return report.String(), nil
}

// checkRetirable は、撤去の途中で失敗し得る読み取りを、何も書かずに全部通し、基準値が在るかを返す。
func checkRetirable(root string) (bool, error) {
	if err := stripDeclarations(root, &strings.Builder{}, true); err != nil {
		return false, err
	}

	if err := checkGate(root); err != nil {
		return false, err
	}

	if _, err := workflowdecl.Drop(root, workflows, true); err != nil {
		return false, err
	}

	baseline := filepath.Join(root, filepath.FromSlash(markerbaseline.File))

	_, err := markerbaseline.Read(baseline)
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if err := files.EnsureWritable(baseline); err != nil {
		return false, err
	}

	_, err = markerbaseline.Scan(root)

	return err == nil, err
}

// checkGate は、印を外した後の ci-gate に切り替えの行が残っていないことを確かめる。
// 印だけが消えて切り替えの行が残ると、何も読まずに成功する検査を必須にしてしまう。
func checkGate(root string) error {
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(gateFile))) //nolint:gosec // 走査ルート配下の固定パス
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return xerrors.Wrap(err, gateFile+unreadable)
	}

	result, err := markers.Strip(string(content), localizationMarker)
	if err != nil {
		return err
	}

	if strings.Contains(result.Content, gateSwitch) {
		return xerrors.Wrap(errGateSwitch, gateFile)
	}

	return nil
}

func stripDeclarations(root string, report *strings.Builder, dryRun bool) error {
	for _, rel := range declarationFiles {
		removed := 0

		changed, err := files.Update(root, rel, func(content string) (string, error) {
			result, err := markers.Strip(content, localizationMarker)
			removed = result.Removed

			return result.Content, err
		}, dryRun)
		if err != nil {
			return err
		}

		if changed {
			fmt.Fprintf(report, "  %s (%d 行)\n", rel, removed)
		}
	}

	return nil
}

// retiredPaths は、消すパスを返す。共有の部品は、使う道具がほかに残らないときだけ含める。
func retiredPaths(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(setupDir)))
	if err != nil {
		return nil, xerrors.Wrap(err, setupDir+unreadable)
	}

	tools := append(slices.Clone(localizationTools), selfDir)

	survives := slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return entry.IsDir() && entry.Name() != sharedDir && !slices.Contains(tools, entry.Name())
	})
	if !survives {
		tools = append(tools, sharedDir)
	}

	doomed := slices.Clone(workflows)
	for _, tool := range tools {
		doomed = append(doomed, setupDir+"/"+tool)
	}

	return doomed, nil
}

// rewriteBaseline は、doomed を除いた印の行数で基準値を書き直す。
func rewriteBaseline(root string, doomed []string) error {
	counted, err := markerbaseline.Scan(root)
	if err != nil {
		return err
	}

	maps.DeleteFunc(counted, func(rel string, _ int) bool {
		return slices.ContainsFunc(doomed, func(gone string) bool { return rel == gone || strings.HasPrefix(rel, gone+"/") })
	})

	return markerbaseline.Write(filepath.Join(root, filepath.FromSlash(markerbaseline.File)), counted)
}

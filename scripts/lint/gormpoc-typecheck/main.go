// Package main は、GORM Gen の DAO を使うテストのファイルが、許した書き方だけを使うかを型まで調べるツール。
//
//	-list:    `go list -race -export -deps -test -json <target>` の出力
//	-imports: `go list -test -json ./...` の出力。省くと、ほかのパッケージからの import は調べない
//	-target:  調べるファイルを含むパッケージ
//	-query:   GORM Gen が生成した query のパッケージ
//	-files:   調べるファイルの名前（カンマ区切り）
//	-out:     結果の JSON の書き出し先
//	-search:  条件の有無で形が変わる検索の書き方も許す。別名・Exists・Not は使えなくなる
//	-also:    query を import してよい別のパッケージと、それを調べた結果の JSON（パッケージ=JSON のカンマ区切り）
//
// 終了コードは、合格が 0、違反が 1、調べられなかったときが 2。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	exitPassed   = 0
	exitViolated = 1
	exitScope    = 2

	reportPerm = 0o600
)

var errNotPassed = xerrors.New("the exempted package has not passed the check")

type (
	options struct {
		list, imports, target, query, out string
		files, also                       []string
		search                            bool
	}

	// result は、書き出す結果です。ScopeError があるときは、違反が無くても合格ではありません。
	result struct {
		Target     string      `json:"target"`
		Passed     bool        `json:"passed"`
		Files      int         `json:"files"`
		ScopeError string      `json:"scopeError,omitempty"`
		Violations []violation `json:"violations"`
	}
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	opts, err := parseOptions(args, stderr)
	if err != nil {
		return exitScope
	}
	res := inspect(opts)
	if err := writeResult(opts.out, res); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitScope
	}
	for _, v := range res.Violations {
		_, _ = fmt.Fprintf(stdout, "%s:%d: %s: %s\n", v.File, v.Line, v.Rule, v.Message)
	}
	switch {
	case res.ScopeError != "":
		_, _ = fmt.Fprintln(stderr, res.ScopeError)
		return exitScope
	case !res.Passed:
		return exitViolated
	}
	return exitPassed
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("gormpoc-typecheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.list, "list", "", "go list -race -export -deps -test -json の出力")
	fs.StringVar(&o.imports, "imports", "", "go list -test -json ./... の出力")
	fs.StringVar(&o.target, "target", "", "調べるファイルを含むパッケージ")
	fs.StringVar(&o.query, "query", "", "生成された query のパッケージ")
	fs.StringVar(&o.out, "out", "", "結果の JSON の書き出し先")
	fs.BoolVar(&o.search, "search", false, "条件の有無で形が変わる検索の書き方も許す")
	files := fs.String("files", "", "調べるファイルの名前（カンマ区切り）")
	also := fs.String("also", "", "query を import してよい別のパッケージと、その結果の JSON")
	if err := fs.Parse(args); err != nil {
		return options{}, xerrors.Wrap(err, "failed to parse flags")
	}
	o.files, o.also = splitList(*files), splitList(*also)
	return o, nil
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' })
}

func inspect(o options) result {
	violations, err := check(o)
	if err != nil {
		return result{Target: o.target, ScopeError: err.Error(), Violations: []violation{}}
	}
	return result{Target: o.target, Passed: len(violations) == 0, Files: len(o.files), Violations: append([]violation{}, violations...)}
}

func check(o options) ([]violation, error) {
	pkgs, err := readList(o.list)
	if err != nil {
		return nil, err
	}
	if o.imports != "" {
		all, err := readList(o.imports)
		if err != nil {
			return nil, err
		}
		also, err := passedPackages(o.also)
		if err != nil {
			return nil, err
		}
		if err := checkImports(all, o.query, append(also, o.target)...); err != nil {
			return nil, err
		}
	}
	units, err := loadUnits(pkgs, o.target)
	if err != nil {
		return nil, err
	}
	return checkUnits(units, o.query, o.search, o.files)
}

// passedPackages は、「パッケージ=結果の JSON」の並びから、合格したパッケージを返します。合格の結果が無いものが 1 つでもあれば失敗します。
func passedPackages(also []string) ([]string, error) {
	pkgs := make([]string, 0, len(also)+1)
	for _, a := range also {
		pkg, path, _ := strings.Cut(a, "=")
		b, err := os.ReadFile(path) //nolint:gosec // 引数で渡された検査の結果
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to read result")
		}
		var res result
		if err := json.Unmarshal(b, &res); err != nil {
			return nil, xerrors.Wrap(err, "failed to parse result")
		}
		if res.Target != pkg || !res.Passed || res.Files == 0 {
			return nil, xerrors.Wrap(errNotPassed, pkg)
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs, nil
}

func readList(path string) (map[string]listed, error) {
	f, err := os.Open(path) //nolint:gosec // 引数で渡された go list の出力
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to open package list")
	}
	defer func() { _ = f.Close() }()
	return decodeList(f)
}

func writeResult(path string, res result) error {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return xerrors.Wrap(err, "failed to encode result")
	}
	if err := os.WriteFile(path, append(b, '\n'), reportPerm); err != nil { //nolint:gosec // 引数で渡された書き出し先
		return xerrors.Wrap(err, "failed to write result")
	}
	return nil
}

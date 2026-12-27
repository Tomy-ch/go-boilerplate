// Package main は、GORM Gen の DAO を使うテストのファイルが、許した書き方だけを使うかを型まで調べるツール。
//
//	-list:    `go list -race -export -deps -test -json <target>` の出力
//	-imports: `go list -test -json ./...` の出力。省くと、ほかのパッケージからの import は調べない
//	-target:  調べるファイルを含むパッケージ
//	-query:   GORM Gen が生成した query のパッケージ
//	-files:   調べるファイルの名前（カンマ区切り）
//	-out:     結果の JSON の書き出し先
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

type (
	options struct {
		list, imports, target, query, out string
		files                             []string
	}

	// result は、書き出す結果です。ScopeError があるときは、違反が無くても合格ではありません。
	result struct {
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
	files := fs.String("files", "", "調べるファイルの名前（カンマ区切り）")
	if err := fs.Parse(args); err != nil {
		return options{}, xerrors.Wrap(err, "failed to parse flags")
	}
	o.files = strings.FieldsFunc(*files, func(r rune) bool { return r == ',' })
	return o, nil
}

func inspect(o options) result {
	violations, err := check(o)
	if err != nil {
		return result{ScopeError: err.Error(), Violations: []violation{}}
	}
	return result{Passed: len(violations) == 0, Files: len(o.files), Violations: append([]violation{}, violations...)}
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
		if err := checkImports(all, o.target, o.query); err != nil {
			return nil, err
		}
	}
	units, err := loadUnits(pkgs, o.target)
	if err != nil {
		return nil, err
	}
	return checkUnits(units, o.query, o.files)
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

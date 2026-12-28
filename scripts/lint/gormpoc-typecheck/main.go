// Package main は、Go のコードが GORM Gen の DAO を許した形だけで使っているかを、型まで調べるツール。
//
//	-list:    `go list -race -export -deps -test -json <target>` の出力
//	-imports: `go list -test -json ./...` の出力。省くと、ほかのパッケージからの import は調べない
//	-target:  調べるファイルを含むパッケージ
//	-query:   GORM Gen が生成した query のパッケージ
//	-files:   調べるファイルの名前（カンマ区切り）
//	-out:     結果の JSON の書き出し先
//
// -all を付けると、-target などの代わりに次を使い、製品のコードをすべて調べる。
//
//	-list:        `go list -export -deps -test -json ./...` の出力
//	-rdb:         DAO（dao/gen）と driver の親のパッケージ
//	-schema:      pg_dump が書いた schema
//	-skip:        調べないパッケージ。その下も含む（カンマ区切り）
//	-allow-empty: DAO の操作が 1 つも無くてもよい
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
		rdb, schema                       string
		files, skip                       []string
		all, allowEmpty                   bool
	}

	// result は、書き出す結果です。ScopeError があるときは、違反が無くても合格ではありません。
	result struct {
		Target     string      `json:"target"`
		Passed     bool        `json:"passed"`
		Files      int         `json:"files"`
		Operations int         `json:"operations,omitempty"`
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
	case opts.all:
		_, _ = fmt.Fprintf(stdout, "DAO の書き方: 違反なし（%d ファイル、操作 %d）\n", res.Files, res.Operations)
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
	fs.BoolVar(&o.all, "all", false, "製品のコードをすべて調べる")
	fs.StringVar(&o.rdb, "rdb", "", "dao/gen と driver の親のパッケージ")
	fs.StringVar(&o.schema, "schema", "", "pg_dump が書いた schema")
	fs.BoolVar(&o.allowEmpty, "allow-empty", false, "DAO の操作が 1 つも無くてもよい")
	skip := fs.String("skip", "", "調べないパッケージ（カンマ区切り）")
	if err := fs.Parse(args); err != nil {
		return options{}, xerrors.Wrap(err, "failed to parse flags")
	}
	o.files, o.skip = splitList(*files), splitList(*skip)
	return o, nil
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' })
}

func inspect(o options) result {
	if o.all {
		pkgs, err := readList(o.list)
		if err != nil {
			return result{ScopeError: err.Error(), Violations: []violation{}}
		}
		res, err := checkProduct(pkgs, o)
		if err != nil {
			res.ScopeError = err.Error()
		}
		return res
	}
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
		if err := checkImports(all, o.query, o.target); err != nil {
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

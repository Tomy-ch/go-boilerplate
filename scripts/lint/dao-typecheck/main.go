// Package main は、Go のコードが GORM Gen の DAO を許した形だけで使っているかを、型まで調べるツール。
//
//	-list:        `go list -export -deps -test -json ./...` の出力
//	-rdb:         DAO（dao/gen）と driver の親のパッケージ
//	-schema:      pg_dump が書いた schema
//	-skip:        調べないパッケージ。その下も含む（カンマ区切り）
//	-allow-empty: DAO の操作が 1 つも無くてもよい
//	-out:         結果の JSON の書き出し先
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
		list, out, rdb, schema string
		skip                   []string
		allowEmpty             bool
	}

	// result は、書き出す結果です。ScopeError があるときは、違反が無くても合格ではありません。
	result struct {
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
	}
	_, _ = fmt.Fprintf(stdout, "DAO の書き方: 違反なし（%d ファイル、操作 %d）\n", res.Files, res.Operations)
	return exitPassed
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("dao-typecheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.list, "list", "", "go list -export -deps -test -json ./... の出力")
	fs.StringVar(&o.out, "out", "", "結果の JSON の書き出し先")
	fs.StringVar(&o.rdb, "rdb", "", "dao/gen と driver の親のパッケージ")
	fs.StringVar(&o.schema, "schema", "", "pg_dump が書いた schema")
	fs.BoolVar(&o.allowEmpty, "allow-empty", false, "DAO の操作が 1 つも無くてもよい")
	skip := fs.String("skip", "", "調べないパッケージ（カンマ区切り）")
	if err := fs.Parse(args); err != nil {
		return options{}, xerrors.Wrap(err, "failed to parse flags")
	}
	o.skip = splitList(*skip)
	return o, nil
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' })
}

func inspect(o options) result {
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

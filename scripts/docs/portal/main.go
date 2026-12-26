// Package main は、docs/ と docs/portal/manifest.yaml から、公開する文書の複製と目次を作る。
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

const (
	defaultDocsDir = "docs"
	portalDir      = "portal"
	navigationFile = "docs.json"
	indexFile      = "index.html"

	filePerm = 0o644
	dirPerm  = 0o755
)

var errUsage = xerrors.New("使い方: portal guides | docs-json | index")

// tool は、生成に使う外部の入出力をまとめて持つ。
type tool struct {
	root   string
	getenv func(string) string
	runner exec.Runner
	stdout io.Writer
	stderr io.Writer
}

func main() {
	t := tool{root: ".", getenv: os.Getenv, runner: exec.OS{}, stdout: os.Stdout, stderr: os.Stderr}

	if err := t.run(context.Background(), os.Args[1:]); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
}

func (t tool) run(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}

	switch args[0] {
	case "guides":
		return t.generateGuides()
	case "docs-json":
		return t.generateNavigation()
	case "index":
		return t.generateIndex(ctx)
	default:
		return errUsage
	}
}

// docsDir は、生成物を置く docs の場所を返す。
func (t tool) docsDir() string {
	return cmp.Or(t.getenv("PORTAL_DOCS_DIR"), defaultDocsDir)
}

// path は name を root から見た場所へ直す。絶対パスはそのまま返す。
func (t tool) path(name string) string {
	if filepath.IsAbs(name) {
		return name
	}

	return filepath.Join(t.root, name)
}

func (t tool) read(name string) ([]byte, error) {
	body, err := os.ReadFile(t.path(name)) //nolint:gosec // G304: manifest と docs/ の走査が決めたパスのみ
	if err != nil {
		return nil, xerrors.Wrap(err, "read "+name)
	}

	return body, nil
}

func (t tool) write(name string, body []byte) error {
	if err := os.WriteFile(t.path(name), body, filePerm); err != nil { //nolint:gosec // G306: 公開する文書なので誰でも読める権限で書く
		return xerrors.Wrap(err, "write "+name)
	}

	return nil
}

// exists は name の有無を返す。有無を確かめられなければエラーを返す。
func (t tool) exists(name string) (bool, error) {
	_, err := os.Stat(t.path(name))
	if err == nil {
		return true, nil
	}
	if xerrors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, xerrors.Wrap(err, "stat "+name)
}

func printf(w io.Writer, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return xerrors.Wrap(err, "write output")
	}

	return nil
}

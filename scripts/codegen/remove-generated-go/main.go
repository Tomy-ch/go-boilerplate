// Package main は、go generate が書いた Go のファイルを消すツール。
//
// 作り直す前に消しておくと、どの生成器ももう書かないファイルが、差分に削除として出る。
package main

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

var (
	// DAO は go generate では作られない。testdata は、別の生成物の写し。
	candidates = []string{
		"*.go",
		":(exclude)internal/infrastructure/rdb/dao/gen",
		":(exclude,glob)**/testdata/**",
	}

	errNone  = xerrors.New("消す生成物が 1 つも見つかりません")
	errList  = xerrors.New("追跡中のファイルを列挙できません")
	errNotGo = xerrors.New("Go として読めません")
)

func main() {
	log.SetFlags(0)

	if err := run(context.Background(), exec.OS{}, ".", os.Stdout); err != nil {
		log.Fatalf("✘ remove-generated-go: %v", err)
	}
}

func run(ctx context.Context, git exec.Runner, root string, stdout io.Writer) error {
	listed, err := git.Output(ctx, root, nil, "git", append([]string{"ls-files", "-z", "--"}, candidates...))
	if err != nil {
		return xerrors.Join(errList, err)
	}

	var doomed []string

	for rel := range strings.FieldsFuncSeq(string(listed), func(r rune) bool { return r == 0 }) {
		generated, err := isGenerated(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return xerrors.Wrap(err, rel)
		}

		if generated {
			doomed = append(doomed, rel)
		}
	}

	if len(doomed) == 0 {
		return errNone
	}

	for _, rel := range doomed {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return xerrors.Wrap(err, "生成物を消せません")
		}
	}

	_, err = fmt.Fprintf(stdout, "生成物を %d 本消しました\n", len(doomed))

	return xerrors.Wrap(err, "結果を書き出せません")
}

// isGenerated は、package の行より前に生成物の印を持つかを返す。作業ツリーに無いファイルは false。
func isGenerated(name string) (bool, error) {
	source, err := os.ReadFile(name) //nolint:gosec // git が列挙した、リポジトリの中のファイル
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, xerrors.Wrap(err, "読めません")
	}

	file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.PackageClauseOnly|parser.ParseComments)
	if err != nil {
		return false, xerrors.Join(errNotGo, err)
	}

	return ast.IsGenerated(file), nil
}

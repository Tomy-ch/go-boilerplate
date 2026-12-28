package main

import (
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	testSuffix     = ".test]"
	externalSuffix = "_test"
)

var (
	errNotListed = xerrors.New("target is not in the package list")
	errTwice     = xerrors.New("a package appears twice in the list")
	errCgo       = xerrors.New("a checked package uses cgo")
	errNoExport  = xerrors.New("no export data")
	errImported  = xerrors.New("the DAO is imported outside the target package")
)

// listed は、go list -json の出力のうち、この検査が使う項目です。
type listed struct {
	ImportPath   string            `json:"importPath"`
	Dir          string            `json:"dir"`
	Export       string            `json:"export"`
	GoFiles      []string          `json:"goFiles"`
	CgoFiles     []string          `json:"cgoFiles"`
	TestGoFiles  []string          `json:"testGoFiles"`
	XTestGoFiles []string          `json:"xTestGoFiles"`
	Imports      []string          `json:"imports"`
	TestImports  []string          `json:"testImports"`
	XTestImports []string          `json:"xTestImports"`
	ImportMap    map[string]string `json:"importMap"`
	Deps         []string          `json:"deps"`
	ForTest      string            `json:"forTest"`
	Module       struct {
		Main bool `json:"main"`
	} `json:"module"`
}

// unit は、型検査を終えた 1 つのパッケージです。
type unit struct {
	fset  *token.FileSet
	files []*ast.File
	info  *types.Info
	pkg   *types.Package
}

func decodeList(r io.Reader) (map[string]listed, error) {
	pkgs := map[string]listed{}
	dec := json.NewDecoder(r)
	for {
		var l listed
		err := dec.Decode(&l)
		if xerrors.Is(err, io.EOF) {
			return pkgs, nil
		}
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to parse package list")
		}
		if _, ok := pkgs[l.ImportPath]; ok {
			return nil, xerrors.Wrap(errTwice, l.ImportPath)
		}
		pkgs[l.ImportPath] = l
	}
}

// loadUnits は、target を、内部のテストを含めた形と、外部のテストの形で読みます。
func loadUnits(pkgs map[string]listed, target string) ([]*unit, error) {
	plain, ok := pkgs[target]
	if !ok {
		return nil, xerrors.Wrap(errNotListed, target)
	}
	if len(plain.CgoFiles) > 0 {
		return nil, xerrors.Wrap(errCgo, target)
	}
	internal, external := testPaths(target)
	sources := []listed{plain}
	if p, ok := pkgs[internal]; ok {
		sources[0] = p
	}
	if !slices.Equal(sources[0].GoFiles, slices.Concat(plain.GoFiles, plain.TestGoFiles)) {
		return nil, xerrors.Wrap(errNotListed, internal)
	}
	if !slices.Equal(pkgs[external].GoFiles, plain.XTestGoFiles) {
		return nil, xerrors.Wrap(errNotListed, external)
	}
	if len(plain.XTestGoFiles) > 0 {
		sources = append(sources, pkgs[external])
	}
	units := make([]*unit, 0, len(sources))
	for _, s := range sources {
		u, err := loadUnit(pkgs, s)
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, nil
}

// testPaths は、target の内部のテストを含めた形と、外部のテストの、一覧での名前を返します。
func testPaths(target string) (string, string) {
	return target + " [" + target + testSuffix, target + externalSuffix + " [" + target + testSuffix
}

func loadUnit(pkgs map[string]listed, source listed) (*unit, error) {
	u := &unit{fset: token.NewFileSet(), info: &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
		Defs:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}}
	for _, name := range source.GoFiles {
		if !filepath.IsAbs(name) {
			name = filepath.Join(source.Dir, name)
		}
		f, err := parser.ParseFile(u.fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to parse source")
		}
		u.files = append(u.files, f)
	}
	lookup := func(path string) (io.ReadCloser, error) {
		if mapped, ok := source.ImportMap[path]; ok {
			path = mapped
		}
		if pkgs[path].Export == "" {
			return nil, xerrors.Wrap(errNoExport, path)
		}
		return os.Open(pkgs[path].Export)
	}
	conf := types.Config{Importer: importer.ForCompiler(u.fset, "gc", lookup)}
	pkg, err := conf.Check(source.ImportPath, u.fset, u.files, u.info)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to type-check")
	}
	// 表の名前の定数は、model を直接 import しないファイルからは読めないので、ここで読む。読めなければ、カタログがモデル無しとして止める。
	for _, p := range pkg.Imports() {
		if dir, ok := strings.CutSuffix(p.Path(), "/query"); ok {
			_, _ = conf.Importer.Import(dir + "/model")
		}
	}
	u.pkg = pkg
	return u, nil
}

// checkImports は、targets とそのテストのほかに、query を import するパッケージが無いことを確かめます。
func checkImports(pkgs map[string]listed, query string, targets ...string) error {
	allowed := make([]string, 0, len(targets))
	for _, target := range targets {
		if _, ok := pkgs[target]; !ok {
			return xerrors.Wrap(errNotListed, target)
		}
		internal, external := testPaths(target)
		allowed = append(allowed, target, internal, external)
	}
	for _, path := range slices.Sorted(maps.Keys(pkgs)) {
		p := pkgs[path]
		if !slices.Contains(allowed, path) && slices.Contains(slices.Concat(p.Imports, p.TestImports, p.XTestImports), query) {
			return xerrors.Wrap(errImported, path)
		}
	}
	return nil
}

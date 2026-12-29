package main

import (
	"bytes"
	"cmp"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fixtureRoot = "go-boilerplate/scripts/lint/dao-typecheck/testdata/"
	rdbPath     = "go-boilerplate/internal/infrastructure/rdb"
	queryPath   = "go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/query"
)

// named は、断片の操作の、固定の名前を付けた始まりです。
const named = `WithContext(rdb.WithQueryName(ctx, "f"))`

// snippetHead は、断片の前に置く宣言です。o と p は、別の表の別名です。
const snippetHead = `package snippet
import (
	"context"
	"database/sql/driver"
	"fmt"
	"math"
	"time"
	legacy "go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/query"
	"go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/model"
	"go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/query"
	rdb "go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/uuid"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)
var (
	_ driver.Valuer
	_ = rdb.WithQueryName
	_ = fmt.Sprint
	_ = math.Pi
	_ time.Time
	_ model.Outbox
	_ uuid.UUID
	_ gen.ResultInfo
	_ = field.NewString
	_ clause.Column
)
const count int32 = 1
func snippet(ctx context.Context, db *gorm.DB, n any, v driver.Valuer, name string, id uuid.UUID, row *model.Outbox) {
	old := legacy.Use(db)
	q, r := query.Use(db), query.Use(db)
	o, p, t := q.Outbox.As("o"), q.Product.As("p"), q.TypeSample.As("t")
	earlier, again, products := q.Outbox.As("earlier"), r.Product.As("p"), q.Product.As("products")
	_, _, _, _, _, _, _, _, _ = old, q, r, o, p, t, earlier, again, products
`

var (
	errGoList = xerrors.New("go list failed")

	fixtures = sync.OnceValues(func() (map[string]listed, error) {
		pkgs, err := goList(
			"-export",
			"-deps",
			"-test",
			fixturePattern("good"),
			fixturePattern("bad"),
			fixturePattern("outside"),
			fixturePattern("implicit"),
			fixturePattern("idle"),
			fixturePattern("product/good"),
			fixturePattern("product/bad"),
		)
		dao := pkgs[rdbPath+systemQuery]
		dao.Dir = "testdata/idle" + systemQuery // 製品の台帳でなく、見本の台帳だけを探させる
		pkgs[rdbPath+systemQuery] = dao
		return pkgs, err
	})
	snippets = sync.OnceValues(newSnippetImporter)
)

type snippetImporter struct {
	mu   sync.Mutex
	fset *token.FileSet
	imp  types.Importer
}

func fixturePattern(name string) string { return "./testdata/" + name }

func goList(args ...string) (map[string]listed, error) {
	//nolint:gosec,noctx // 引数は、この試験の中の固定の文字列だけ。
	out, err := exec.Command("go", append([]string{"list", "-json"}, args...)...).Output()
	if err != nil {
		return nil, xerrors.Join(errGoList, err)
	}
	return decodeList(bytes.NewReader(out))
}

func newSnippetImporter() (*snippetImporter, error) {
	pkgs, err := fixtures()
	if err != nil {
		return nil, err
	}
	exprs, err := goList("-export", rdbPath+exprDir, rdbPath+exprDir+sampleDir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	return &snippetImporter{fset: fset, imp: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(cmp.Or(pkgs[path].Export, exprs[path].Export))
	})}, nil
}

func fixtureList(t *testing.T) map[string]listed {
	t.Helper()
	pkgs, err := fixtures()
	require.NoError(t, err)
	return pkgs
}

func snippetUnit(t *testing.T, source string) *unit {
	t.Helper()
	return snippetAt(t, "snippet", source)
}

// snippetAt は、source を、path のパッケージのファイルとして型検査します。
func snippetAt(t *testing.T, path, source string) *unit {
	t.Helper()
	s, err := snippets()
	require.NoError(t, err)
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := parser.ParseFile(s.fset, "snippet.go", source, parser.SkipObjectResolution)
	require.NoError(t, err)
	u := &unit{fset: s.fset, files: []*ast.File{f}, info: &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{},
		Defs: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{},
	}}
	conf := types.Config{Importer: s.imp}
	u.pkg, err = conf.Check(path, s.fset, u.files, u.info)
	require.NoError(t, err)
	return u
}

// newChecker は、入口の変数までを読ませた checker と、exprs を型検査した式を返します。
func newChecker(t *testing.T, exprs ...string) (*checker, []ast.Expr) {
	t.Helper()
	var b strings.Builder
	b.WriteString(snippetHead)
	for _, e := range exprs {
		b.WriteString("\tuse(" + e + ")\n")
	}
	b.WriteString("}\nfunc use(...any) {}\n")
	u := snippetUnit(t, b.String())
	c := &checker{
		unit:    u,
		file:    u.files[0],
		catalog: importedCatalog(t, u.pkg),
		dao:     []string{queryPath}, driver: rdbPath + driverDir,
		queries: map[types.Object]bool{},
		aliases: map[types.Object]alias{},
		op:      &operation{},
	}
	body := functionBody(t, u.files[0], "snippet")
	var out []ast.Expr
	for _, s := range body.List {
		switch s := s.(type) {
		case *ast.AssignStmt:
			c.entry(s)
		case *ast.ExprStmt:
			call, ok := s.X.(*ast.CallExpr)
			require.True(t, ok)
			out = append(out, call.Args...)
		}
	}
	return c, out
}

func importedCatalog(t *testing.T, pkg *types.Package) *catalog {
	t.Helper()
	for _, p := range pkg.Imports() {
		if p.Path() == queryPath {
			cat, err := readCatalog(p)
			require.NoError(t, err)
			return cat
		}
	}
	require.FailNow(t, "the sample DAO is not imported")
	return nil
}

func verdicts(es []ast.Expr, f func(ast.Expr) bool) []bool {
	out := make([]bool, 0, len(es))
	for _, e := range es {
		out = append(out, f(e))
	}
	return out
}

func functionBody(t *testing.T, f *ast.File, name string) *ast.BlockStmt {
	t.Helper()
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name {
			return fn.Body
		}
	}
	require.FailNow(t, "function not found", name)
	return nil
}

func callOf(t *testing.T, e ast.Expr) *ast.CallExpr {
	t.Helper()
	call, ok := e.(*ast.CallExpr)
	require.True(t, ok)
	return call
}

func selectorOf(t *testing.T, e ast.Expr) *ast.SelectorExpr {
	t.Helper()
	s, ok := callOf(t, e).Fun.(*ast.SelectorExpr)
	require.True(t, ok)
	return s
}

func literalOf(t *testing.T, e ast.Expr) *ast.CompositeLit {
	t.Helper()
	l, ok := e.(*ast.CompositeLit)
	require.True(t, ok)
	return l
}

func kvOf(t *testing.T, e ast.Expr) *ast.KeyValueExpr {
	t.Helper()
	kv, ok := literalOf(t, e).Elts[0].(*ast.KeyValueExpr)
	require.True(t, ok)
	return kv
}

func outboxOf(t *testing.T, c *checker) *table {
	t.Helper()
	for _, a := range c.aliases {
		if a.table.name == "Outbox" {
			return a.table
		}
	}
	require.FailNow(t, "outbox is not aliased")
	return nil
}

func (c *checker) rules() []string {
	rules := make([]string, 0, len(c.violations))
	for _, v := range c.violations {
		rules = append(rules, v.Rule)
	}
	return rules
}

// ruled は、source の式に check を当て、残った違反の規則が want だけかを確かめる試験を返します。
func ruled(check func(*testing.T, *checker, ast.Expr), source, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		c, es := newChecker(t, source)
		check(t, c, es[0])
		assert.Equal(t, want, strings.Join(c.rules(), " "))
	}
}

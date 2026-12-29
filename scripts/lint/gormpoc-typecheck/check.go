package main

import (
	"cmp"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	genPath    = "gorm.io/gen"
	fieldPath  = "gorm.io/gen/field"
	clausePath = "gorm.io/gorm/clause"
	gormPath   = "gorm.io/gorm"

	rulePosition  = "position"
	ruleMethod    = "method"
	ruleUnfinish  = "unfinished"
	ruleGorm      = "gorm"
	ruleEmpty     = "empty"
	ruleTable     = "table"
	ruleColType   = "col-type"
	ruleTautology = "tautology"
	ruleValueType = "value-type"
	ruleNil       = "nil"
	ruleClause    = "clause"
	ruleColumn    = "column"
)

var (
	// valuePaths は、DAO のほかに、値を決まった位置でだけ使ってよいパッケージです。
	valuePaths = []string{genPath, fieldPath, clausePath}

	errFileCount   = xerrors.New("a checked file must appear exactly once")
	errNoOperation = xerrors.New("a checked file has no DAO operation")
	errOutside     = xerrors.New("a file outside the check uses the DAO")
	errNoFiles     = xerrors.New("no files to check")
)

type (
	// violation は、許した形に当てはまらない 1 か所です。
	violation struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Rule    string `json:"rule"`
		Message string `json:"message"`
	}

	// alias は、As で付けた表の別名です。
	alias struct {
		table *table
		name  string
	}

	// checker は、許した形を先に読み取り、残った DAO の値をすべて違反にします。
	// product は、製品だけの規則も当てることを表します。
	checker struct {
		*unit
		*catalog

		dao        []string
		driver     string
		expr       string
		search     bool
		product    bool
		queries    map[types.Object]bool
		aliases    map[types.Object]alias
		parts      map[types.Object]*part
		file       *ast.File
		guarded    []token.Pos
		op         *operation
		operations int
		fixed      []fixedUse
		results    map[types.Object]bool
		violations []violation
	}
)

// checkUnits は、names のファイルを調べ、ほかのファイルが query の値を使っていないことを確かめます。
func checkUnits(units []*unit, query string, names []string) ([]violation, error) {
	if len(names) == 0 {
		return nil, errNoFiles
	}
	var found []string
	var out []violation
	for _, u := range units {
		for _, f := range u.files {
			name := filepath.Base(u.fset.Position(f.Pos()).Filename)
			if !slices.Contains(names, name) {
				if usesQuery(u, f, query) {
					return nil, xerrors.Wrap(errOutside, name)
				}
				continue
			}
			found = append(found, name)
			vs, err := checkFile(u, f, query)
			if err != nil {
				return nil, xerrors.Wrap(err, name)
			}
			out = append(out, vs...)
		}
	}
	slices.Sort(found)
	if !slices.Equal(found, slices.Sorted(slices.Values(names))) {
		return nil, xerrors.Wrap(errFileCount, strings.Join(names, ","))
	}
	slices.SortFunc(out, func(a, b violation) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Rule, b.Rule))
	})
	return out, nil
}

func usesQuery(u *unit, f *ast.File, query string) bool {
	used := false
	ast.Inspect(f, func(n ast.Node) bool {
		if e, ok := n.(ast.Expr); ok && u.touches(e, query) {
			used = true
		}
		return !used
	})
	return used
}

func checkFile(u *unit, f *ast.File, query string) ([]violation, error) {
	cat, err := newCatalog(u.pkg, query)
	if err != nil {
		return nil, err
	}
	c := &checker{
		unit: u, catalog: cat, dao: []string{query}, queries: map[types.Object]bool{}, aliases: map[types.Object]alias{},
		parts: map[types.Object]*part{},
	}
	c.walk(f)
	if c.operations == 0 {
		return nil, errNoOperation
	}
	return c.violations, nil
}

// touches は、e の型か、e が指すものが、paths のパッケージに属すかを返します。
func (u *unit) touches(e ast.Expr, paths ...string) bool {
	if u.belongs(u.info.Types[e].Type, paths) {
		return true
	}
	obj := u.object(e)
	if obj == nil || obj.Pkg() == nil || !slices.Contains(paths, obj.Pkg().Path()) || isResultInfo(obj.Type()) {
		return false
	}
	if s, ok := e.(*ast.SelectorExpr); ok && u.info.Selections[s] != nil {
		return !isResultInfo(u.info.Selections[s].Recv())
	}
	return true
}

func (u *unit) belongs(t types.Type, paths []string) bool {
	switch t := types.Unalias(t).(type) {
	case *types.Named:
		if isResultInfo(t) {
			return false
		}
		if t.Obj().Pkg() != nil && slices.Contains(paths, t.Obj().Pkg().Path()) {
			return true
		}
		return slices.ContainsFunc(slices.Collect(t.TypeArgs().Types()),
			func(arg types.Type) bool { return u.belongs(arg, paths) })
	case *types.Map:
		return u.belongs(t.Key(), paths) || u.belongs(t.Elem(), paths)
	case interface{ Elem() types.Type }:
		return u.belongs(t.Elem(), paths)
	case *types.Interface:
		return slices.ContainsFunc(slices.Collect(t.EmbeddedTypes()), func(e types.Type) bool { return u.belongs(e, paths) })
	case *types.Tuple:
		return slices.ContainsFunc(slices.Collect(t.Variables()),
			func(v *types.Var) bool { return u.belongs(v.Type(), paths) })
	}
	return false
}

// isResultInfo は、t が、影響した行の数を返すだけの gen.ResultInfo かを返します。
func isResultInfo(t types.Type) bool {
	n, ok := deref(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == genPath && n.Obj().Name() == "ResultInfo"
}

func (u *unit) object(e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return u.info.Uses[e]
	case *ast.SelectorExpr:
		return u.info.Uses[e.Sel]
	}
	return nil
}

// function は、call が呼ぶ関数かメソッドを返します。関数の値を呼ぶ形なら nil です。
func (u *unit) function(call *ast.CallExpr) *types.Func {
	fn, _ := u.object(call.Fun).(*types.Func)
	return fn
}

func isIn(fn *types.Func, paths ...string) bool {
	return fn != nil && fn.Pkg() != nil && slices.Contains(paths, fn.Pkg().Path())
}

func (u *unit) text(e ast.Expr) (string, bool) {
	v := u.info.Types[e].Value
	if v == nil || v.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(v), true
}

func (c *checker) report(at token.Pos, rule, message string) {
	p := c.fset.Position(at)
	c.violations = append(c.violations, violation{
		File: filepath.Base(p.Filename), Line: p.Line, Rule: rule, Message: message,
	})
}

// walk は、n の中の DAO の操作を調べ、操作のほかに現れた DAO の値を違反にします。
func (c *checker) walk(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			return c.parts[c.info.Defs[n.Name]] == nil && !c.clauseDecl(n) && !c.exprDecl(n)
		case *ast.AssignStmt:
			return !c.entry(n) && !c.fixedResult(n)
		case *ast.CallExpr:
			if c.sampled(n) {
				return false
			}
			if c.isChain(n) || c.fixedSQL(n) {
				c.operation(n)
				return false
			}
		}
		e, ok := n.(ast.Expr)
		return !ok || c.plain(e)
	})
}

// operation は、結果を読む式の外にある操作 call を調べます。固定の SQL は、呼ぶ前に調べてあります。
func (c *checker) operation(call *ast.CallExpr) {
	if !c.isChain(call) {
		c.report(call.Pos(), ruleFixed, "固定の SQL の結果の Error を読んでいない")
		return
	}
	if c.op != nil && c.op.inPart {
		c.operations++
		c.report(call.Pos(), rulePart, "部品の関数の中に DAO の操作がある")
		return
	}
	outer := c.op
	c.op = &operation{}
	if _, finished := c.chain(call); !finished {
		c.report(call.Pos(), ruleUnfinish, "操作を終わりのメソッドまで続けて書いていない")
	}
	c.op = outer
}

// plain は、DAO の操作でない式を調べ、中へ進んでよいかを返します。
func (c *checker) plain(e ast.Expr) bool {
	if c.touches(e, append(c.dao, valuePaths...)...) {
		c.report(e.Pos(), rulePosition, "DAO の値を、許した位置の外で使っている: "+types.ExprString(e))
		return false
	}
	if c.parts[c.object(e)] != nil {
		c.report(e.Pos(), rulePosition, "部品の関数を、許した位置の外で使っている: "+types.ExprString(e))
		return false
	}
	if c.results[c.object(e)] {
		c.report(e.Pos(), ruleFixed, "固定の SQL の結果から、Error と RowsAffected のほかを使っている")
		return false
	}
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return true
	}
	if c.readsFixed(s) {
		return false
	}
	if n, ok := deref(c.typeOf(s.X)).(*types.Named); ok && isGormDB(n) {
		c.report(s.Sel.Pos(), ruleGorm, "*gorm.DB を DAO を通さずに使っている: "+s.Sel.Name)
		return false
	}
	c.walk(s.X)
	return false
}

func isGormDB(n *types.Named) bool {
	return n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == gormPath && n.Obj().Name() == "DB"
}

func (u *unit) typeOf(e ast.Expr) types.Type {
	if t := u.info.Types[e].Type; t != nil {
		return types.Unalias(t)
	}
	return types.Typ[types.Invalid]
}

// entry は、query.Use と表の別名を、新しい変数に 1 回だけ入れる文かを返し、その変数を覚えます。
func (c *checker) entry(s *ast.AssignStmt) bool {
	if s.Tok != token.DEFINE || len(s.Lhs) != len(s.Rhs) {
		return false
	}
	vars := make([]types.Object, len(s.Lhs))
	for i, l := range s.Lhs {
		id, ok := l.(*ast.Ident)
		if !ok || c.info.Defs[id] == nil {
			return false
		}
		vars[i] = c.info.Defs[id]
	}
	sources := make([]alias, len(s.Rhs))
	for i, r := range s.Rhs {
		a, ok := c.source(r)
		if !ok {
			return false
		}
		sources[i] = a
	}
	for i, a := range sources {
		if a.table == nil {
			c.queries[vars[i]] = true
			continue
		}
		c.aliases[vars[i]] = a
	}
	return true
}

// source は、e が入口の形なら真を返します。表の別名なら、その表と名前も返します。
func (c *checker) source(e ast.Expr) (alias, bool) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || call.Ellipsis.IsValid() || !isIn(c.function(call), c.dao...) {
		return alias{}, false
	}
	s, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return alias{}, false
	}
	var a alias
	switch s.Sel.Name {
	case "Use":
	case "As":
		_, again := ast.Unparen(s.X).(*ast.Ident)
		a.table = c.tableRef(s.X)
		if a.name, _ = c.text(call.Args[0]); c.search && !c.product || again || a.table == nil || a.name == "" || c.product && !isPlainName(a.name) {
			return alias{}, false
		}
	default:
		return alias{}, false
	}
	c.walk(call.Args[0])
	return a, true
}

func (c *checker) tableRef(e ast.Expr) *table {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return c.aliases[c.info.Uses[e]].table
	case *ast.SelectorExpr:
		if id, ok := ast.Unparen(e.X).(*ast.Ident); ok && c.queries[c.info.Uses[id]] {
			return c.tables[c.info.Uses[e.Sel]]
		}
	}
	return nil
}

func (c *checker) columnRef(e ast.Expr) *column {
	s, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok || c.tableRef(s.X) == nil {
		return nil
	}
	col := c.columns[c.info.Uses[s.Sel]]
	if (c.search || c.product) && col != nil {
		c.op.use(c.usageOf(s.X, col.table))
	}
	return col
}

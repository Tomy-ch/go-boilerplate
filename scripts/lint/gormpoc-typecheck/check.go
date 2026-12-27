package main

import (
	"cmp"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"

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

	// checker は、1 つのファイルを調べます。許した形を先に読み取り、残った DAO の値をすべて違反にします。
	checker struct {
		*unit
		*catalog
		query      string
		queries    map[types.Object]bool
		aliases    map[types.Object]*table
		operations int
		violations []violation
	}
)

// checkUnits は、names のファイルを調べ、ほかのファイルが query の値を使っていないことを確かめます。
func checkUnits(units []*unit, query string, names []string) ([]violation, error) {
	if len(names) == 0 {
		return nil, errNoFiles
	}
	found := map[string]int{}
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
			found[name]++
			vs, err := checkFile(u, f, query)
			if err != nil {
				return nil, xerrors.Wrap(err, name)
			}
			out = append(out, vs...)
		}
	}
	if i := slices.IndexFunc(names, func(name string) bool { return found[name] != 1 }); i >= 0 {
		return nil, xerrors.Wrap(errFileCount, names[i])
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
		unit: u, catalog: cat, query: query, queries: map[types.Object]bool{}, aliases: map[types.Object]*table{},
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
		case *ast.AssignStmt:
			return !c.entry(n)
		case *ast.CallExpr:
			if c.isChain(n) {
				if _, finished := c.chain(n); !finished {
					c.report(n.Pos(), ruleUnfinish, "操作を終わりのメソッドまで続けて書いていない")
				}
				return false
			}
		}
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		return c.plain(e)
	})
}

// plain は、DAO の操作でない式を調べ、中へ進んでよいかを返します。
func (c *checker) plain(e ast.Expr) bool {
	if c.touches(e, genPath, fieldPath, clausePath, c.query) {
		c.report(e.Pos(), rulePosition, "DAO の値を、許した位置の外で使っている: "+types.ExprString(e))
		return false
	}
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return true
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
	sources := make([]*table, len(s.Rhs))
	for i, r := range s.Rhs {
		t, ok := c.source(r)
		if !ok {
			return false
		}
		sources[i] = t
	}
	for i, t := range sources {
		if t == nil {
			c.queries[vars[i]] = true
			continue
		}
		c.aliases[vars[i]] = t
	}
	return true
}

// source は、e が入口の形なら真を返します。表の別名なら、その表も返します。
func (c *checker) source(e ast.Expr) (*table, bool) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || call.Ellipsis.IsValid() || !isIn(c.function(call), c.query) {
		return nil, false
	}
	s, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return nil, false
	}
	var t *table
	switch s.Sel.Name {
	case "Use":
	case "As":
		if t = c.tableRef(s.X); t == nil {
			return nil, false
		}
	default:
		return nil, false
	}
	c.walk(call.Args[0])
	return t, true
}

func (c *checker) tableRef(e ast.Expr) *table {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return c.aliases[c.info.Uses[e]]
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
	return c.columns[c.info.Uses[s.Sel]]
}

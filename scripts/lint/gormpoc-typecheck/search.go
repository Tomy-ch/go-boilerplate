package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

const (
	ilikeSQL    = "? ILIKE ?"
	ilikeArgs   = 3
	minCombined = 2
	countMethod = "Count"

	rulePart     = "part"
	ruleCombine  = "combine"
	ruleCount    = "count"
	ruleUnjoined = "unjoined"
	ruleILike    = "ilike"
)

var (
	texts      = []string{"text", "character varying"}
	countable  = []string{"Join", "Where"}
	partEnders = []string{"Find", scanMethod, countMethod}
	readers    = []string{"Find", "Take", scanMethod, countMethod}
)

type (
	// part は、条件か並び順の並びを組み立てて返す関数です。
	part struct {
		decl  *ast.FuncDecl
		order bool
		used  []usage
	}

	usage struct {
		at    token.Pos
		table *table
	}

	operation struct {
		tables   []*table
		used     []usage
		steps    []string
		selected []selected
		omitted  []*column
		hasPart  bool
		inPart   bool
	}
)

func (o *operation) use(at token.Pos, t *table) {
	if u := (usage{at: at, table: t}); !slices.Contains(o.used, u) {
		o.used = append(o.used, u)
	}
}

// joined は、検索のとき、操作の中で列を使ってよい表に、t を足します。
func (c *checker) joined(t *table) {
	if c.search {
		c.op.tables = append(c.op.tables, t)
	}
}

// readParts は、f の部品の関数を、使う側より先に調べます。
func (c *checker) readParts(f *ast.File) {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if order, ok := c.partKind(fn); ok {
			p := &part{decl: fn, order: order}
			c.parts[c.info.Defs[fn.Name]] = p
			c.readPart(p)
			c.op = nil
		}
	}
}

// partKind は、fn が部品の関数の形なら真を返します。並び順の部品なら、1 つめも真です。
func (c *checker) partKind(fn *ast.FuncDecl) (bool, bool) {
	sig, ok := c.info.Defs[fn.Name].Type().(*types.Signature)
	if !ok || sig.Recv() != nil || sig.Params().Len() == 0 || sig.Results().Len() != 1 ||
		!c.isQueryType(sig.Params().At(0).Type()) {
		return false, false
	}
	s, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Slice)
	if !ok {
		return false, false
	}
	order := isNamed(s.Elem(), fieldPath, "Expr")
	return order, order || isNamed(s.Elem(), genPath, "Condition")
}

func (c *checker) isQueryType(t types.Type) bool {
	return slices.ContainsFunc(c.dao, func(dao string) bool { return isNamed(deref(t), dao, "Query") })
}

func isNamed(t types.Type, path, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == path && n.Obj().Name() == name
}

func (c *checker) readPart(p *part) {
	c.op = &operation{inPart: true}
	if p.decl.Body == nil {
		c.report(p.decl.Pos(), rulePart, "部品の関数に中身が無い")
		return
	}
	c.partParams(p.decl)
	body := p.decl.Body.List
	out := c.partVariable(body[0])
	if out == nil {
		c.refusePart(body[0])
		return
	}
	last := len(body) - 1
	if r, ok := body[last].(*ast.ReturnStmt); !ok || len(r.Results) != 1 || !c.isVariable(r.Results[0], out) {
		c.refusePart(body[last])
	}
	for _, s := range body[1:last] {
		c.partStmt(s, out, p.order)
	}
	p.used = c.op.used
}

func (c *checker) refusePart(s ast.Stmt) {
	c.report(s.Pos(), rulePart, "部品の関数に書けない文")
}

// partParams は、最初の引数を DAO の入口として覚え、ほかの引数が DAO の値なら違反にします。
func (c *checker) partParams(fn *ast.FuncDecl) {
	first := true
	for _, f := range fn.Type.Params.List {
		for _, name := range f.Names {
			obj := c.info.Defs[name]
			if first {
				c.queries[obj] = true
			} else if c.belongs(obj.Type(), c.paths()) {
				c.report(name.Pos(), rulePart, "部品の関数が DAO の値を受け取っている: "+name.Name)
			}
			first = false
		}
	}
}

// partVariable は、s が初期値の無い変数 1 つの宣言なら、その変数を返します。
func (c *checker) partVariable(s ast.Stmt) types.Object {
	d, ok := s.(*ast.DeclStmt)
	if !ok {
		return nil
	}
	g, ok := d.Decl.(*ast.GenDecl)
	if !ok || len(g.Specs) != 1 {
		return nil
	}
	v, ok := g.Specs[0].(*ast.ValueSpec)
	if !ok || len(v.Names) != 1 || len(v.Values) != 0 {
		return nil
	}
	return c.info.Defs[v.Names[0]]
}

func (c *checker) isVariable(e ast.Expr, v types.Object) bool {
	id, ok := ast.Unparen(e).(*ast.Ident)
	return ok && c.info.Uses[id] == v
}

func (c *checker) partStmt(s ast.Stmt, out types.Object, order bool) {
	switch s := s.(type) {
	case *ast.BlockStmt:
		for _, inner := range s.List {
			c.partStmt(inner, out, order)
		}
		return
	case *ast.IfStmt:
		if s.Init != nil {
			break
		}
		c.walk(s.Cond)
		c.partStmt(s.Body, out, order)
		if s.Else != nil {
			c.partStmt(s.Else, out, order)
		}
		return
	case *ast.AssignStmt:
		added := c.appended(s, out)
		if added == nil {
			break
		}
		for _, e := range added {
			if order {
				c.order(e)
			} else {
				c.condition(e)
			}
		}
		return
	}
	c.refusePart(s)
}

// appended は、s が out = append(out, ...) なら、足す式を返します。
func (c *checker) appended(s *ast.AssignStmt, out types.Object) []ast.Expr {
	if s.Tok != token.ASSIGN || len(s.Lhs) != 1 || !c.isVariable(s.Lhs[0], out) {
		return nil
	}
	call, ok := ast.Unparen(s.Rhs[0]).(*ast.CallExpr)
	if !ok || call.Ellipsis.IsValid() || len(call.Args) < 2 || !c.isVariable(call.Args[0], out) {
		return nil
	}
	if b, ok := c.object(call.Fun).(*types.Builtin); !ok || b.Name() != "append" {
		return nil
	}
	return call.Args[1:]
}

// searchStep は、検索のときだけ扱いの違うメソッドを調べます。1 つめは、ここで扱ったかどうかです。
func (c *checker) searchStep(call *ast.CallExpr, name string) (bool, bool) {
	switch {
	case name == "Not":
		return true, false
	case name == countMethod:
		return true, true
	case (name == "Where" || name == "Order") && call.Ellipsis.IsValid():
		c.expand(call.Args[0])
		return true, true
	}
	return false, false
}

// expand は、部品の関数の戻り値を、その場で展開して渡す形だけを許します。
func (c *checker) expand(arg ast.Expr) {
	call, ok := ast.Unparen(arg).(*ast.CallExpr)
	if !ok {
		c.refuse(arg, rulePosition)
		return
	}
	p := c.parts[c.object(call.Fun)]
	if p == nil || !c.isQuery(call.Args[0]) {
		c.refuse(arg, rulePosition)
		return
	}
	c.walkAll(call.Args[1:])
	c.op.hasPart = true
	for _, u := range p.used {
		c.op.use(call.Pos(), u.table)
	}
}

func (c *checker) isQuery(e ast.Expr) bool {
	id, ok := ast.Unparen(e).(*ast.Ident)
	return ok && c.queries[c.info.Uses[id]]
}

// finish は、終わりのメソッドまで読んだ操作の、全体で決まる誤りを調べます。
func (c *checker) finish(name *ast.Ident) {
	if c.op.hasPart && !slices.Contains(partEnders, name.Name) {
		c.report(name.Pos(), rulePart, "部品の関数を使う操作の終わりに使えないメソッド: "+name.Name)
	}
	if name.Name == countMethod && slices.ContainsFunc(c.op.steps, func(s string) bool { return !slices.Contains(countable, s) }) {
		c.report(name.Pos(), ruleCount, "Count の前に、件数を変え得るメソッドがある")
	}
	if !slices.Contains(readers, name.Name) {
		return
	}
	c.checkJoined(0)
}

// checkJoined は、操作の from 番目から後に使った列が、それまでに結合した表のものかを調べます。
func (c *checker) checkJoined(from int) {
	for _, u := range c.op.used[from:] {
		if !slices.Contains(c.op.tables, u.table) {
			c.report(u.at, ruleUnjoined, "結合していない表の列を使っている: "+u.table.name)
		}
	}
	c.op.used = c.op.used[:from]
}

// searchCondition は、e が検索のときだけ許す条件の形なら真を返し、中を調べます。
func (c *checker) searchCondition(e ast.Expr) bool {
	switch call, name := c.fieldFunction(e); name {
	case "Or":
		c.combine(call)
	case "NewUnsafeFieldRaw":
		c.ilike(call)
	default:
		return false
	}
	return true
}

// fieldFunction は、e が field のパッケージの関数の呼び出しなら、その呼び出しと名前を返します。
func (c *checker) fieldFunction(e ast.Expr) (*ast.CallExpr, string) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil, ""
	}
	fn := c.function(call)
	if !isIn(fn, fieldPath) || fn.Signature().Recv() != nil {
		return nil, ""
	}
	return call, fn.Name()
}

// combine は、Or と、その中の And を調べます。引数が 1 つの Or は、GORM が前の条件と「または」でつなぐので違反にします。
func (c *checker) combine(call *ast.CallExpr) {
	if len(call.Args) < minCombined || call.Ellipsis.IsValid() {
		c.report(call.Pos(), ruleCombine, "Or と And には、2 つ以上の条件をその場に書く")
		return
	}
	for _, a := range call.Args {
		if inner, name := c.fieldFunction(a); name == "And" {
			c.combine(inner)
			continue
		}
		c.condition(a)
	}
}

func (c *checker) ilike(call *ast.CallExpr) {
	if sql, _ := c.text(call.Args[0]); sql != ilikeSQL || len(call.Args) != ilikeArgs || call.Ellipsis.IsValid() {
		c.refuse(call, ruleILike)
		return
	}
	target, value := call.Args[1], call.Args[2]
	_, s := c.columnCall(target)
	if s == nil || s.Sel.Name != "RawExpr" {
		c.refuse(target, ruleILike)
		return
	}
	col := c.wantColumn(s.X)
	if col == nil {
		return
	}
	if !slices.Contains(texts, col.db) {
		c.report(target.Pos(), ruleColType, "ILIKE: "+col.db+" の列")
		return
	}
	if t := c.typeOf(value); !types.Identical(t, types.Typ[types.String]) {
		c.report(value.Pos(), ruleValueType, "ILIKE に "+types.TypeString(t, (*types.Package).Name)+" の値")
		return
	}
	c.walk(value)
}

package main

import (
	"cmp"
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
	ruleAlias    = "alias"
	ruleILike    = "ilike"
	ruleOffset   = "offset"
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
		inner []usage
	}

	// usage は、SQL での表の名前と、それを書いた場所です。行のロックに書いた名前だけのものは、table が nil です。
	// output は、中の副問い合わせが、行を絞らない所（Select か Order）だけで使ったことを表します。
	usage struct {
		at     token.Pos
		table  *table
		name   string
		output bool
	}

	// operation は、1 つの問い合わせを読む間の状態です。副問い合わせなら、outer がその外側です。
	operation struct {
		outer    *operation
		tables   []usage
		inner    []usage
		used     []usage
		steps    []string
		paths    []string
		selected []selected
		ordered  []ast.Expr
		filters  []ast.Expr

		joinAliases []usage

		aggregates []ast.Expr
		sums       []ast.Expr
		groups     []ast.Expr
		left       []string
		omitted    []*column
		hasPart    bool
		loose      bool // Where に、空になり得る部品の関数を展開した
		inPart     bool
		partOrder  bool
		locked     bool
		lateral    []string
		clauses    int
		union      *united
		valued     *valueSource
		byColumn   bool
		nested     bool       // 中の副問い合わせに、部品の関数か行のロックがある
		open       []ast.Expr // 書き込みで断る副問い合わせ。入れ子の中のものも含む
	}
)

func within(at token.Pos, e ast.Expr) bool {
	return e.Pos() <= at && at < e.End()
}

func (o *operation) use(u usage) {
	if !slices.Contains(o.used, u) {
		o.used = append(o.used, u)
	}
}

// forget は、e の中の列を、結合した表との照合から外します。SQL に表の名前が出ない列と、別の違反にする列に使います。
func (o *operation) forget(e ast.Expr) {
	o.used = slices.DeleteFunc(o.used, func(u usage) bool { return within(u.at, e) })
}

// outputs は、at が Select か Order の中かを返します。
func (o *operation) outputs(at token.Pos) bool {
	return slices.ContainsFunc(o.selected, func(s selected) bool { return within(at, s.at) }) ||
		slices.ContainsFunc(o.ordered, func(e ast.Expr) bool { return within(at, e) })
}

func (o *operation) has(u usage) bool {
	return slices.ContainsFunc(o.tables, func(t usage) bool { return t.name == u.name && (u.table == nil || t.table == u.table) })
}

// usageOf は、t を指す e の、SQL での表の名前と場所を返します。別名が無ければ、DB の表の名前です。
func (c *checker) usageOf(e ast.Expr, t *table) usage {
	return usage{at: e.Pos(), table: t, name: cmp.Or(c.aliases[c.object(e)].name, t.db)}
}

// joined は、操作の中で列を使ってよい表に、e の指す t を足します。
func (c *checker) joined(e ast.Expr, t *table) {
	if t == nil {
		return
	}
	u := c.usageOf(e, t)
	if c.op.has(usage{name: u.name}) {
		c.report(u.at, ruleAlias, "1 つの操作の中で、同じ名前の表を 2 回使っている: "+u.name)
	}
	c.op.tables = append(c.op.tables, u)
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
		!slices.ContainsFunc(c.dao, func(dao string) bool { return isNamed(deref(sig.Params().At(0).Type()), dao, "Query") }) {
		return false, false
	}
	s, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Slice)
	if !ok {
		return false, false
	}
	order := isNamed(s.Elem(), fieldPath, "Expr")
	return order, order || isNamed(s.Elem(), genPath, "Condition")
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
	p.used, p.inner = c.op.used, c.op.inner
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
			} else if c.belongs(obj.Type(), append(c.dao, valuePaths...)) {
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
	default:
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
		return true, c.op.outer == nil && !call.Ellipsis.IsValid() && len(call.Args) == 1 && c.exists(call.Args[0])
	case name == countMethod:
		return true, true
	case (name == "Where" || name == "Order") && call.Ellipsis.IsValid():
		c.expand(call.Args[0])
		c.op.loose = c.op.loose || name == "Where"
		if name == "Order" {
			c.op.partOrder = true
			c.op.ordered = append(c.op.ordered, call.Args[0])
		}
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
		u.at = call.Pos()
		c.op.use(u)
	}
	for _, u := range p.inner {
		u.at = call.Pos()
		c.op.inner = append(c.op.inner, u)
	}
}

func (c *checker) isQuery(e ast.Expr) bool {
	id, ok := ast.Unparen(e).(*ast.Ident)
	return ok && c.queries[c.info.Uses[id]]
}

// finish は、終わりのメソッドまで読んだ操作の、全体で決まる誤りを調べます。
func (c *checker) finish(name *ast.Ident) {
	if len(c.op.paths) > 0 && (name.Name != "Find" && name.Name != "Take" ||
		slices.ContainsFunc(c.op.steps, func(step string) bool {
			return !slices.Contains([]string{preloadMethod, joinsMethod, "Where", "Not", "Order", "Clauses", "Limit", "Offset"}, step)
		})) {
		c.report(name.Pos(), ruleMethod, "Preload と Joins は親行をそのまま取得する Find と Take に限る")
	}
	if c.op.hasPart && !slices.Contains(partEnders, name.Name) {
		c.report(name.Pos(), rulePart, "部品の関数を使う操作の終わりに使えないメソッド: "+name.Name)
	}
	if name.Name == countMethod && slices.ContainsFunc(c.op.steps, func(s string) bool { return s != "Not" && !slices.Contains(countable, s) }) {
		c.report(name.Pos(), ruleCount, "Count の前に、件数を変え得るメソッドがある")
	}
	if slices.Contains(c.op.steps, "Offset") && (!slices.Contains([]string{"Find", scanMethod}, name.Name) ||
		!slices.Contains(c.op.steps, "Order") || !slices.Contains(c.op.steps, "Limit")) {
		c.report(name.Pos(), ruleOffset, "Offset を、Order と Limit のある Find か Scan のほかで使っている")
	}
	c.finishDistinct(name)
	c.finishAggregate(name)
	c.finishLeftJoin(name)
	c.finishUnion(name)
	c.finishValueFrom(name)
	c.finishByColumn(name)
	c.finishAlias(name.Pos(), name.Name)
	reads := slices.Contains(readers, name.Name)
	if c.search && !reads && slices.Contains(c.op.steps, "Not") {
		c.report(name.Pos(), ruleMethod, "検索の Not(gen.Exists(...)) は読み取りに限る")
	}
	if !reads && len(c.op.open) > 0 {
		c.report(c.op.open[0].Pos(), ruleEmpty, "書き込みの行を選ぶ副問い合わせが、空になり得る部品の関数を使っているか、外側の列を使わない Exists で、行を絞らない")
	}
	if !reads && (slices.Contains(c.op.steps, "Join") || len(c.op.lateral) > 0) {
		c.report(name.Pos(), ruleMethod, name.Name+" の前に Join か JoinLateral がある")
	}
	c.closeOperation()
}

// finishAlias は、Joins の関連の別名と問い合わせ内の表名の衝突を調べます。
// 別名を付けた表では、GORM と Gen が別名を正しく書けない操作も断ります。
func (c *checker) finishAlias(at token.Pos, name string) {
	for _, alias := range c.op.joinAliases {
		if c.op.has(alias) {
			c.report(alias.at, ruleAlias, "Joins の関連の別名が問い合わせ内の表の名前と重なる: "+alias.name)
		}
	}
	if len(c.op.tables) == 0 || c.op.tables[0].name == c.op.tables[0].table.db {
		return
	}
	if name == "UpdateSimple" {
		c.report(at, ruleAlias, "UpdateSimple で更新する表に、別名を付けている")
	}
	chosen := func(s string) bool { return s == "Select" || s == distinctMethod }
	if len(c.op.tables) > 1 && name != countMethod && !slices.ContainsFunc(c.op.steps, chosen) {
		c.report(at, ruleAlias, "別名を付けた表に結合して Select を書かないと、別名でなく表の名前で列を読んで失敗する")
	}
}

// closeOperation は、最後まで読んだ操作の表の名前を調べます。副問い合わせなら、その中の表の名前を外側へ渡します。
func (c *checker) closeOperation() {
	c.checkJoined(0)
	for _, u := range c.op.inner {
		if c.op.has(usage{name: u.name}) {
			c.report(u.at, ruleAlias, "副問い合わせの表の名前が、外側の表と同じ: "+u.name)
		}
	}
	if outer := c.op.outer; outer != nil {
		outer.inner = slices.Concat(outer.inner, c.op.inner, c.op.tables)
		outer.open = append(outer.open, c.op.open...)
		outer.nested = outer.nested || c.op.nested || c.op.hasPart || c.op.locked
	}
}

// checkJoined は、操作の from 番目から後に使った表が、それまでに結合した表かを調べます。
// 副問い合わせで見つからない列は、外側の表のものかもしれないので、外側へ渡します。
func (c *checker) checkJoined(from int) {
	for _, u := range c.op.used[from:] {
		switch {
		case c.op.has(u):
		case c.op.outer != nil && u.table != nil:
			u.output = u.output || c.op.outputs(u.at)
			c.op.outer.use(u)
		default:
			c.report(u.at, ruleUnjoined, "結合していない表を使っている: "+u.name)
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

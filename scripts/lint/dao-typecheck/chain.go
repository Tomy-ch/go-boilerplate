package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"go-boilerplate/internal/infrastructure/rdb/dao"
)

const (
	preloadMethod = "Preload"
	joinsMethod   = "Joins"
	relationPath  = "RelationPath"
	ruleJoinOn    = "join-on"
)

const timestamptz = "timestamp with time zone"

var (
	compares  = []string{"EqCol", "LtCol", "LteCol"}
	valued    = []string{"Eq", "Neq", "Gt", "Gte", "Lt", "Lte"}
	lists     = []string{"In", "NotIn"}
	nullTests = []string{"IsNull", "IsNotNull"}
	numbers   = []string{"smallint", "integer", "bigint", "numeric"}
	finishers = []string{"Find", "Take", "Create", "Delete", "UpdateSimple", scanMethod}
)

// isChain は、call が DAO の操作の一部かを返します。
func (c *checker) isChain(call *ast.CallExpr) bool {
	_, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	fn := c.function(call)
	return ok && isIn(fn, append(c.dao, genPath)...) && fn.Signature().Recv() != nil
}

// chain は、WithContext から call までの操作を調べます。表と、終わりのメソッドかどうかを返します。
// 表を決められなければ nil を返します。許していないメソッドは、終わりのメソッドと同じに扱います。
func (c *checker) chain(call *ast.CallExpr) (*table, bool) {
	s, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return nil, false
	}
	var t *table
	first := s.Sel.Name == "WithContext"
	if first {
		t = c.tableRef(s.X)
	}
	if inner, ok := ast.Unparen(s.X).(*ast.CallExpr); !first && ok && c.isChain(inner) {
		t, _ = c.chain(inner)
	} else if t == nil {
		c.refuse(s.X, rulePosition)
	}
	if first {
		c.joined(s.X, t)
		c.queryName(call.Args)
		c.walkAll(call.Args)
		return t, false
	}
	finished := slices.Contains(finishers, s.Sel.Name) || c.search && s.Sel.Name == countMethod
	if finished && t != nil {
		c.operations++
	}
	if !c.step(call, s.Sel, t) {
		c.report(s.Sel.Pos(), ruleMethod, "許していないメソッド: "+s.Sel.Name)
		return t, true
	}
	if finished {
		c.finish(s.Sel)
	}
	c.op.steps = append(c.op.steps, s.Sel.Name)
	return t, finished
}

func (c *checker) walkAll(es []ast.Expr) {
	for _, e := range es {
		c.walk(e)
	}
}

func (c *checker) association(e ast.Expr, t *table, join bool) bool {
	var options []*ast.CallExpr
	for {
		call, ok := ast.Unparen(e).(*ast.CallExpr)
		if !ok || c.exprPart(e, relationPath) != nil {
			break
		}
		s, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || c.function(call) == nil || len(call.Args) == 0 || call.Ellipsis.IsValid() ||
			(s.Sel.Name != "On" && (s.Sel.Name != "Order" || join)) {
			return false
		}
		options = append(options, call)
		e = s.X
	}
	c.checkJoinOn(e, options, join)
	t = c.followPath(e, t, join)
	if t == nil {
		return false
	}
	outer := c.op
	c.op = &operation{}
	c.joined(e, t)
	for _, option := range options {
		for _, arg := range option.Args {
			if c.function(option).Name() == "Order" {
				c.order(arg)
			} else {
				c.condition(arg)
			}
		}
	}
	c.closeOperation()
	c.op = outer
	return true
}

func (c *checker) checkJoinOn(path ast.Expr, options []*ast.CallExpr, join bool) {
	if !join || len(options) == 0 {
		return
	}
	switch {
	case c.exprPart(path, relationPath) != nil:
		c.report(options[0].Pos(), ruleJoinOn, "多段の Joins では On の別名が合わないため、条件付きの関連は Preload を使う")
		return
	case len(c.op.steps) != 0 || len(c.op.paths) != 0:
		c.report(options[0].Pos(), ruleJoinOn, "Joins の On は WithContext の直後の最初の関連に置く")
		return
	}
	for _, option := range options {
		for _, arg := range option.Args {
			if _, s := c.columnCall(arg); s == nil || !slices.Contains(valued, s.Sel.Name) {
				c.report(arg.Pos(), ruleJoinOn, "Joins の On が SQL に残すのは値との比較だけ。ほかの条件は Preload を使う")
			}
		}
	}
}

func (c *checker) followPath(e ast.Expr, t *table, join bool) *table {
	steps := []ast.Expr{e}
	if path := c.exprPart(e, relationPath); path != nil {
		if path.Ellipsis.IsValid() || len(path.Args) < 2 {
			return nil
		}
		steps = path.Args
	}
	var path strings.Builder
	for _, step := range steps {
		s, ok := ast.Unparen(step).(*ast.SelectorExpr)
		if !ok || t == nil || c.tableRef(s.X) != t {
			return nil
		}
		a, ok := t.relations[c.info.Uses[s.Sel]]
		if !ok || join && a.many {
			return nil
		}
		path.WriteString("." + s.Sel.Name)
		t = nil
		for _, target := range c.tables {
			if target.row == a.row {
				t = target
				break
			}
		}
		c.checkJoinAlias(s.Sel.Pos(), path.String(), t, join)
	}
	key := path.String()
	if t == nil || slices.Contains(c.op.paths, key) {
		return nil
	}
	c.op.paths = append(c.op.paths, key)
	return t
}

func (c *checker) checkJoinAlias(at token.Pos, path string, t *table, join bool) {
	if !join || t == nil {
		return
	}
	alias := strings.ReplaceAll(strings.TrimPrefix(path, "."), ".", "__")
	if !slices.ContainsFunc(c.op.joinAliases, func(u usage) bool { return u.name == alias }) {
		c.op.joinAliases = append(c.op.joinAliases, usage{at: at, name: alias})
	}
	var rootColumns map[string]*column
	if len(c.op.tables) > 0 {
		rootColumns = c.op.tables[0].table.columns
	}
	for _, column := range slices.Sorted(maps.Keys(t.columns)) {
		switch result := alias + "__" + column; {
		case len(result) > maxName:
			c.report(at, ruleAlias, "Joins の関連 "+alias+" は列の別名が 63 バイトを超えるため、Preload を使う")
			return
		case strings.Contains(column, "__"):
			c.report(at, ruleAlias, "Joins の関連 "+alias+" の列 "+column+" に関連の区切りと同じ __ があるため、Preload を使う")
			return
		case rootColumns[result] != nil || rootColumns[dao.ColumnLookupName(result)] != nil:
			c.report(at, ruleAlias, "Joins の列の別名 "+result+" が親の列として読まれるため、Preload を使う")
			return
		}
	}
}

// step は、操作の 1 つのメソッドの引数を調べます。許していないメソッドなら偽を返します。
func (c *checker) step(call *ast.CallExpr, name *ast.Ident, t *table) bool {
	each := func(check func(ast.Expr)) {
		for _, a := range call.Args {
			check(a)
		}
	}
	if name.Name == "Where" || name.Name == "Not" {
		c.op.filters = append(c.op.filters, call.Args...)
		c.notEmpty(call, name)
	}
	if c.search {
		if handled, ok := c.searchStep(call, name.Name); handled {
			return ok
		}
	}
	if c.selectStep(call, name, t) {
		return true
	}
	switch name.Name {
	case preloadMethod, joinsMethod:
		if c.op.outer != nil || len(call.Args) == 0 || call.Ellipsis.IsValid() {
			return false
		}
		for _, arg := range call.Args {
			if !c.association(arg, t, name.Name == joinsMethod) {
				return false
			}
		}
	case "Order":
		c.notEmpty(call, name)
		each(c.order)
	case "Where", "Not":
		each(c.condition)
	case "Join":
		c.join(call.Args, true)
	case "Clauses":
		each(func(e ast.Expr) { c.clause(e, t) })
	case "Returning":
		c.returning(call.Args, t)
	case "UpdateSimple":
		c.notEmpty(call, name)
		each(func(e ast.Expr) { c.assignment(e, t) })
	case "Create":
		c.created(call, name, t)
		c.notEmpty(call, name)
		c.walkAll(call.Args)
	case "Offset":
		c.offset(name)
		c.walkAll(call.Args)
	case "Find", "Take":
		c.refuseNamed()
		c.walkAll(call.Args)
	case "Delete", "Limit":
		c.walkAll(call.Args)
	default:
		return false
	}
	return true
}

func (c *checker) offset(name *ast.Ident) {
	if slices.Contains(c.op.steps, name.Name) {
		c.report(name.Pos(), ruleOffset, "Offset を 2 回書いている")
	}
	if c.op.outer != nil {
		c.report(name.Pos(), ruleOffset, "Offset を副問い合わせに書いている")
	}
}

// refuseNamed は、モデルの項目では受け取れない、別の名前を付けた列と表の全部の列を違反にします。
func (c *checker) refuseNamed() {
	for _, s := range c.op.selected {
		if s.named {
			c.refuse(s.at, ruleScan)
		}
	}
}

// selectStep は、列の選択と除外、重複の除外、集計の単位、左の結合、受け取る先を指定するメソッドを調べます。ほかのメソッドなら偽を返します。
func (c *checker) selectStep(call *ast.CallExpr, name *ast.Ident, t *table) bool {
	switch name.Name {
	case "Select":
		c.notEmpty(call, name)
		for _, s := range c.op.selected {
			c.op.forget(s.at)
		}
		c.op.selected = nil
		for _, a := range call.Args {
			c.selects(a)
		}
		return true
	case distinctMethod:
		c.distinct(call, name)
		return true
	case "Group":
		c.group(call, name)
		return true
	case leftJoinMethod:
		c.leftJoin(call, name)
		return true
	case "Omit":
		c.omits(call.Args, t)
		return true
	case scanMethod:
		if !c.scanUUIDs(call.Args[0]) {
			c.scan(call.Args[0])
		}
		return true
	}
	return false
}

func (c *checker) distinct(call *ast.CallExpr, name *ast.Ident) {
	c.notEmpty(call, name)
	if c.op.outer != nil || slices.Contains(c.op.steps, distinctMethod) {
		c.report(name.Pos(), ruleDistinct, "Distinct を、副問い合わせに書いているか、2 回書いている")
	}
	for _, a := range call.Args {
		if col := c.wantColumn(a); col != nil {
			c.op.selected = append(c.op.selected, selected{at: a, table: col.table, col: col, name: col.name})
		}
	}
}

// finishDistinct は、Distinct のある操作が、Join と Where だけを一緒に使い、Scan で終わるかを調べます。
func (c *checker) finishDistinct(name *ast.Ident) {
	if !slices.Contains(c.op.steps, distinctMethod) {
		return
	}
	allowed := append([]string{distinctMethod}, countable...)
	if name.Name != scanMethod || slices.ContainsFunc(c.op.steps, func(s string) bool { return !slices.Contains(allowed, s) }) {
		c.report(name.Pos(), ruleDistinct, "Distinct を、Join と Where のほかと一緒に使っているか、Scan のほかで終えている")
	}
}

// omits は、Omit で外す列を覚えます。t の列だけを許します。
func (c *checker) omits(args []ast.Expr, t *table) {
	for _, a := range args {
		col := c.wantColumn(a)
		if col == nil {
			continue
		}
		c.op.forget(a)
		c.op.omitted = append(c.op.omitted, col)
		if t != nil && col.table != t {
			c.report(a.Pos(), ruleTable, t.name+" の操作で "+col.table.name+" の列を外している")
		}
	}
}

func (c *checker) notEmpty(call *ast.CallExpr, name *ast.Ident) {
	if len(call.Args) == 0 {
		c.report(name.Pos(), ruleEmpty, name.Name+" に引数が無い")
	}
}

func (c *checker) refuse(e ast.Expr, rule string) {
	c.report(e.Pos(), rule, "許した形でない: "+types.ExprString(e))
}

func (c *checker) wantColumn(e ast.Expr) *column {
	col := c.columnRef(e)
	if col == nil {
		c.refuse(e, rulePosition)
	}
	return col
}

func (c *checker) order(e ast.Expr) {
	c.op.ordered = append(c.op.ordered, e)
	if call, s := c.columnCall(e); call != nil && (s.Sel.Name == "Desc" || s.Sel.Name == "Asc") {
		e = s.X
	}
	if _, result := c.aggregate(e); result != nil {
		return
	}
	c.wantColumn(e)
}

// join は、結合する表と条件を調べます。inner は、条件に合わない左の行が消える結合であることを表します。
func (c *checker) join(args []ast.Expr, inner bool) {
	t := c.tableRef(args[0])
	if t == nil {
		c.refuse(args[0], rulePosition)
	}
	if len(args) == 1 {
		c.report(args[0].Pos(), ruleEmpty, "Join に条件が無い")
	}
	c.joined(args[0], t)
	from := len(c.op.used)
	for _, on := range args[1:] {
		c.condition(on)
	}
	for _, u := range c.op.used[from:] {
		if inner && slices.Contains(c.op.left, u.name) {
			c.report(u.at, ruleLeftJoin, "LeftJoin した表の列で Join すると、右に行の無い左の行が消える: "+u.name)
		}
	}
	c.checkJoined(from)
}

// columnCall は、e が列や式のメソッドの呼び出しなら、その呼び出しと、呼んだメソッドを返します。
func (c *checker) columnCall(e ast.Expr) (*ast.CallExpr, *ast.SelectorExpr) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil, nil
	}
	s, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if fn := c.function(call); !ok || !isIn(fn, fieldPath) || fn.Signature().Recv() == nil {
		return nil, nil
	}
	return call, s
}

func (c *checker) condition(e ast.Expr) {
	if c.exprCall(e) || c.search && c.searchCondition(e) || c.exists(e) || !c.op.inPart && c.inSubquery(e) {
		return
	}
	call, s := c.columnCall(e)
	if call == nil {
		c.refuse(e, rulePosition)
		return
	}
	col := c.wantColumn(s.X)
	if col == nil {
		return
	}
	switch name := s.Sel.Name; {
	case slices.Contains(compares, name):
		c.compare(call.Args[0], s, col)
	case slices.Contains(valued, name):
		c.values(call, col)
	case slices.Contains(lists, name):
		c.notEmpty(call, s.Sel)
		if name == "NotIn" {
			c.filledList(call)
		}
		c.values(call, col)
	case slices.Contains(nullTests, name):
	default:
		c.report(s.Sel.Pos(), ruleMethod, "条件に使えないメソッド: "+name)
	}
}

// exists は、e が gen.Exists なら真を返し、中の問い合わせを調べます。
func (c *checker) exists(e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	if fn := c.function(call); !isIn(fn, genPath) || fn.Name() != "Exists" {
		return false
	}
	from := len(c.op.used)
	sub := c.subquery(call.Args[0])
	c.keepOpen(call.Args[0], sub)
	if sub != nil && !slices.ContainsFunc(c.op.used[from:], func(u usage) bool { return !u.output }) {
		c.op.open = append(c.op.open, call.Args[0])
	}
	return true
}

// subquery は、e を副問い合わせとして調べ、読んだ中身を返します。DAO の操作でなければ、違反にして nil を返します。
func (c *checker) subquery(e ast.Expr) *operation {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || !c.isChain(call) {
		c.refuse(e, rulePosition)
		return nil
	}
	outer := c.op
	inner := &operation{outer: outer, inPart: outer.inPart}
	c.op = inner
	c.chain(call)
	c.finishAlias(e.Pos(), "")
	c.closeOperation()
	c.op = outer
	return inner
}

func (c *checker) compare(arg ast.Expr, s *ast.SelectorExpr, col *column) {
	db, _, ok := c.expression(arg)
	base := arg
	if call, add := c.columnCall(arg); add != nil && add.Sel.Name == "Add" {
		// 0 を足した値は元の列と同じで、正の定数を足した値より小さいかは、常に真になる。
		if n := c.info.Types[call.Args[0]].Value; n != nil && (constant.Sign(n) == 0 || constant.Sign(n) > 0 && s.Sel.Name != "EqCol") {
			base = add.X
		}
	}
	switch {
	case !ok:
	case db != col.db:
		c.report(arg.Pos(), ruleColType, s.Sel.Name+": "+col.db+" と "+db)
	case c.sameColumn(s.X, base):
		c.report(arg.Pos(), ruleTautology, s.Sel.Name+": 同じ列どうし")
	}
}

// sameColumn は、a と b が、SQL で同じ表の同じ列になるかを返します。別名が無ければ、DB の表の名前で比べます。
func (c *checker) sameColumn(a, b ast.Expr) bool {
	col := c.columnRef(a)
	if col == nil || col != c.columnRef(b) {
		return false
	}
	x, _ := ast.Unparen(a).(*ast.SelectorExpr)
	y, _ := ast.Unparen(b).(*ast.SelectorExpr)
	return c.usageOf(x.X, col.table).name == c.usageOf(y.X, col.table).name
}

// expression は、e の PostgreSQL の型を返します。元になる列があれば、その列も返します。
// 決められない形なら、違反にして偽を返します。
func (c *checker) expression(e ast.Expr) (string, *column, bool) {
	if col := c.columnRef(e); col != nil {
		return col.db, col, true
	}
	call, s := c.columnCall(e)
	if call == nil {
		c.refuse(e, rulePosition)
		return "", nil, false
	}
	if s.Sel.Name == "Now" && c.isBlankTime(s.X) {
		return timestamptz, nil, true
	}
	col := c.wantColumn(s.X)
	if col == nil {
		return "", nil, false
	}
	if !c.isAddition(s, col) {
		c.report(s.Sel.Pos(), ruleMethod, "式に使えないメソッド: "+s.Sel.Name)
		return "", nil, false
	}
	c.values(call, col)
	return col.db, col, true
}

func (*checker) isAddition(s *ast.SelectorExpr, col *column) bool {
	return s.Sel.Name == "Add" && slices.Contains(numbers, col.db)
}

// isBlankTime は、e が、どの列でもないことを明示した field.NewTime("", "") かを返します。
func (c *checker) isBlankTime(e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	fn := c.function(call)
	if !isIn(fn, fieldPath) || fn.Name() != "NewTime" {
		return false
	}
	return !slices.ContainsFunc(call.Args, func(a ast.Expr) bool {
		v, ok := c.text(a)
		return !ok || v != ""
	})
}

// assignment は、t の列への代入を調べます。
func (c *checker) assignment(e ast.Expr, t *table) {
	if c.valueOrNull(e, t) || c.setSubquery(e, t) {
		return
	}
	call, s := c.columnCall(e)
	if call == nil {
		c.refuse(e, rulePosition)
		return
	}
	// Add は、右辺に元の列を表の名前つきで書く。
	col := c.assigned(s.X, t, s.Sel.Name == "Add")
	if col == nil {
		return
	}
	switch name := s.Sel.Name; {
	case name == "Null":
		c.wantNullable(s.X, col)
	case name == "Value" || c.isAddition(s, col):
		c.values(call, col)
	case name == "SetCol":
		if db, _, ok := c.expression(call.Args[0]); ok && db != col.db {
			c.report(call.Args[0].Pos(), ruleColType, "SetCol: "+col.db+" と "+db)
		}
	default:
		c.report(s.Sel.Pos(), ruleMethod, "代入に使えないメソッド: "+name)
	}
}

func (c *checker) values(call *ast.CallExpr, col *column) {
	if call.Ellipsis.IsValid() {
		s, ok := c.typeOf(call.Args[0]).Underlying().(*types.Slice)
		if !ok || !types.Identical(s.Elem(), deref(col.model)) {
			c.report(call.Args[0].Pos(), ruleValueType, "展開した値の型が "+col.db+" の列と違う")
			return
		}
		c.walk(call.Args[0])
		return
	}
	for _, a := range call.Args {
		c.value(a, col)
	}
}

// value は、e の型が col のモデルの型と同じかを調べます。NULL を許す列では、ポインタを外した型も許します。
func (c *checker) value(e ast.Expr, col *column) {
	if c.info.Types[e].IsNil() {
		c.report(e.Pos(), ruleNil, "型の無い nil を渡している")
		return
	}
	t := c.typeOf(e)
	if !types.Identical(t, col.model) && !types.Identical(t, deref(col.model)) {
		c.report(e.Pos(), ruleValueType, col.db+" の列に "+types.TypeString(t, (*types.Package).Name)+" の値")
		return
	}
	c.walk(e)
}

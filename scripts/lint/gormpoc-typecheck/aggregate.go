package main

import (
	"go/ast"
	"go/types"
	"maps"
	"slices"
	"strings"
)

const (
	leftJoinMethod = "LeftJoin"
	ruleAggregate  = "aggregate"
	ruleLeftJoin   = "left-join"
)

// sums は、合計の部品として許す SQL と、渡す列の型です。どちらも、NULL になる合計を 0 にします。
var sums = map[string][]string{
	"COALESCE(SUM(?), 0)::BIGINT":      {fieldPath + ".Number[int64]"},
	"COALESCE(SUM(? * ?), 0)::NUMERIC": {fieldPath + ".ValuerNumber[go-boilerplate/pkg/decimal.Decimal]", fieldPath + ".Number[int32]"},
}

// aggregate は、e が 列.Count()・列.Distinct().Count()・列.Sum() か、合計の部品なら、その（1 つめの）列と、結果を受け取る型を返します。違えば、型は nil です。
// 列.Sum() は、結果の型が bigint に決まる smallint と integer の、NULL の無い列だけを許します。
func (c *checker) aggregate(e ast.Expr) (*column, types.Type) {
	if args := c.sumPart(e); len(args) > 0 {
		return c.aggregatePart(e, args)
	}
	call, s := c.columnCall(e)
	if call == nil || s.Sel.Name != countMethod && s.Sel.Name != "Sum" {
		return nil, nil
	}
	base, sum := s.X, s.Sel.Name == "Sum"
	if inner, d := c.columnCall(base); !sum && inner != nil && d.Sel.Name == distinctMethod {
		base = d.X
	}
	col := c.wantColumn(base)
	if c.op.outer != nil || c.op.inPart {
		c.refuse(e, ruleAggregate)
	}
	c.op.aggregates = append(c.op.aggregates, e)
	if sum {
		c.op.sums = append(c.op.sums, e)
		if col != nil && (isNullable(col) || !slices.Contains([]string{"smallint", "integer"}, col.db)) {
			c.report(e.Pos(), ruleAggregate, "合計の型が bigint に決まらない列: "+col.db)
		}
	}
	return col, types.Typ[types.Int64]
}

func (c *checker) sumPart(e ast.Expr) []ast.Expr {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil
	}
	fn := c.function(call)
	if fn == nil || !c.isExpr(fn.Pkg()) || !isSum(resultOf(fn.Signature())) {
		return nil
	}
	return call.Args
}

func (c *checker) aggregatePart(e ast.Expr, args []ast.Expr) (*column, types.Type) {
	if c.op.outer != nil || c.op.inPart {
		c.refuse(e, ruleAggregate)
	}
	c.op.aggregates = append(c.op.aggregates, e)
	cols := make([]*column, len(args))
	for i, a := range args {
		cols[i] = c.wantColumn(a)
	}
	if cols[0] == nil {
		return nil, types.Typ[types.Invalid]
	}
	return cols[0], deref(cols[0].model)
}

func isSum(t types.Type) bool {
	return isNamed(t, fieldPath, "genericsField")
}

// sumDecl は、sig と、NewUnsafeFieldRaw に渡す sql・args が、sums のどれかと同じで、引数の列を順に 1 回ずつ使うかを返します。
func (c *checker) sumDecl(sig *types.Signature, sql string, args []ast.Expr) bool {
	want, ok := sums[sql]
	if !ok || sig.Params().Len() != len(want) || len(args) != len(want) {
		return false
	}
	for i, a := range args {
		_, s := c.columnCall(a)
		param := sig.Params().At(i)
		if s == nil || c.object(s.X) != param || types.TypeString(types.Unalias(param.Type()), nil) != want[i] {
			return false
		}
	}
	return true
}

func isNullable(col *column) bool {
	_, ok := types.Unalias(col.model).(*types.Pointer)
	return ok
}

func (c *checker) group(call *ast.CallExpr, name *ast.Ident) {
	c.notEmpty(call, name)
	if c.op.outer != nil {
		c.report(name.Pos(), ruleAggregate, "Group を副問い合わせに書いている")
	}
	for _, a := range call.Args {
		c.wantColumn(a)
	}
	c.op.groups = append(c.op.groups, call.Args...)
}

func (c *checker) leftJoin(call *ast.CallExpr, name *ast.Ident) {
	c.join(call.Args, false)
	if c.op.outer != nil {
		c.report(name.Pos(), ruleLeftJoin, "LeftJoin を副問い合わせに書いている")
	}
	if t := c.tableRef(call.Args[0]); t != nil {
		c.op.left = append(c.op.left, c.usageOf(call.Args[0], t).name)
	}
}

func (c *checker) finishAggregate(name *ast.Ident) {
	if len(c.op.aggregates) == 0 && len(c.op.groups) == 0 {
		return
	}
	if name.Name != scanMethod || c.op.partOrder || slices.Contains(c.op.steps, "Clauses") {
		c.report(name.Pos(), ruleAggregate, "集計を、Scan のほかで終えているか、部品の関数で並べているか、行のロックと一緒に使っている")
	}
	for _, e := range c.op.sums {
		if len(c.op.groups) == 0 || c.fromLeft(e) {
			c.report(e.Pos(), ruleAggregate, "Group が無いか LeftJoin した表の列なので、NULL になり得る合計")
		}
	}
	plain := slices.Clone(c.op.ordered)
	for _, s := range c.op.selected {
		plain = append(plain, s.at)
	}
	for _, e := range plain {
		if !slices.ContainsFunc(c.op.aggregates, func(a ast.Expr) bool { return within(a.Pos(), e) }) && !c.isGrouped(e) {
			c.report(e.Pos(), ruleAggregate, "Group で決まらない列: "+types.ExprString(e))
		}
	}
}

// isGrouped は、e の列か、その表の主キーのすべてが、Group にあるかを返します。
func (c *checker) isGrouped(e ast.Expr) bool {
	from, col := c.columnOf(e)
	if from == nil {
		return true
	}
	keys := map[*column]struct{}{}
	for _, g := range c.op.groups {
		by, key := c.columnOf(g)
		if by == nil || key == nil || by.name != from.name {
			continue
		}
		if key == col {
			return true
		}
		if key.isKey {
			keys[key] = struct{}{}
		}
	}
	return from.table.identifiedBy(len(keys))
}

// columnOf は、列のメソッドを除いた e の表と列を返します。ALL なら列は nil で、DAO の列でなければ表も nil です。
func (c *checker) columnOf(e ast.Expr) (*usage, *column) {
	for call, s := c.columnCall(e); call != nil; call, s = c.columnCall(e) {
		e = s.X
	}
	s, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return nil, nil
	}
	t := c.tableRef(s.X)
	if t == nil {
		return nil, nil
	}
	u := c.usageOf(s.X, t)
	return &u, c.columns[c.info.Uses[s.Sel]]
}

// identifiedBy は、主キーの列のうち n 個が決まれば t の行が決まるかを返します。主キーの無い表では、偽です。
func (t *table) identifiedBy(n int) bool {
	for _, col := range t.columns {
		if col.isKey {
			n--
		}
	}
	return n == 0 && slices.ContainsFunc(slices.Collect(maps.Values(t.columns)), func(col *column) bool { return col.isKey })
}

func isKeyTag(tag string) bool {
	return strings.Contains(tag, ";primaryKey")
}

func (c *checker) fromLeft(e ast.Expr) bool {
	from, _ := c.columnOf(e)
	return from != nil && slices.Contains(c.op.left, from.name)
}

// received は、選んだ列 s を受け取る項目の型を返します。LeftJoin した表の列は、NULL を受け取れる型にします。
func (c *checker) received(s selected) types.Type {
	if s.result != nil {
		return s.result
	}
	if isNullable(s.col) || !c.fromLeft(s.at) {
		return s.col.model
	}
	return types.NewPointer(s.col.model)
}

func (c *checker) finishLeftJoin(name *ast.Ident) {
	if len(c.op.left) == 0 {
		return
	}
	if name.Name != scanMethod || slices.Contains(c.op.steps, "Clauses") {
		c.report(name.Pos(), ruleLeftJoin, "LeftJoin のある操作を、Scan のほかで終えているか、行のロックと一緒に使っている")
	}
	for _, u := range c.op.used {
		if slices.Contains(c.op.left, u.name) && slices.ContainsFunc(c.op.filters, func(e ast.Expr) bool { return within(u.at, e) }) {
			c.report(u.at, ruleLeftJoin, "LeftJoin した表の列を条件に使うと、右に行の無い左の行が消える: "+u.name)
		}
	}
}

package main

import (
	"go/ast"
	"go/constant"
	"go/types"
	"maps"
	"slices"
)

const excluded = "excluded"

// literal は、e が clause の name をその場に書いたものなら、項目の名前と値を返します。
func (c *checker) literal(e ast.Expr, name string) (map[string]ast.Expr, bool) {
	l, ok := ast.Unparen(e).(*ast.CompositeLit)
	if !ok || !isClause(c.typeOf(l), name) {
		return nil, false
	}
	fields := map[string]ast.Expr{}
	for _, el := range l.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		id, ok := kv.Key.(*ast.Ident)
		if !ok {
			return nil, false
		}
		fields[id.Name] = kv.Value
	}
	return fields, true
}

func isClause(t types.Type, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == clausePath && n.Obj().Name() == name
}

// clause は、表 t の操作へ渡す句を調べます。
func (c *checker) clause(e ast.Expr, t *table) {
	c.op.clauses++
	if c.lateral(e) || c.union(e) || c.valueFrom(e, t) || c.byColumn(e) {
		return
	}
	if f, ok := c.literal(e, "Locking"); ok {
		c.op.locked = true
		if len(c.op.lateral) > 0 {
			c.report(e.Pos(), ruleClause, "JoinLateral を、行のロックと一緒に使っている")
		}
		c.locking(e, f)
		return
	}
	if f, ok := c.literal(e, "Returning"); ok {
		if v, ok := f["Columns"]; ok {
			c.columnNames(v, t, 0)
		}
		return
	}
	if f, ok := c.literal(e, "OnConflict"); ok {
		c.onConflict(e, f, t)
		return
	}
	c.refuse(e, ruleClause)
}

func (c *checker) locking(e ast.Expr, fields map[string]ast.Expr) {
	// GORM は、後の Locking で前のものを置き換え、名前が空なら OF を書かない。
	c.op.used = slices.DeleteFunc(c.op.used, func(u usage) bool { return u.table == nil })
	var lock usage
	for key, v := range fields {
		if key == "Table" {
			f, ok := c.literal(v, "Table")
			if !ok || len(f) != 1 || f["Name"] == nil {
				c.refuse(e, ruleClause)
				return
			}
			v = f["Name"]
		}
		name, ok := c.text(v)
		if !ok || c.product && key == "Table" && name != "" && !isPlainName(name) {
			c.refuse(e, ruleClause)
			return
		}
		if key == "Table" {
			lock = usage{at: v.Pos(), name: name}
		}
	}
	if c.product && lock.name != "" {
		c.op.use(lock)
	}
}

func (c *checker) onConflict(e ast.Expr, fields map[string]ast.Expr, t *table) {
	target := 0
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		v := fields[key]
		switch key {
		case "Columns":
			target++
			c.columnNames(v, t, 1)
		case "OnConstraint":
			target++
			if name, ok := c.text(v); !ok || name == "" {
				c.refuse(v, ruleClause)
			}
		case "DoNothing":
			if b := c.info.Types[v].Value; b == nil || !constant.BoolVal(b) {
				c.refuse(v, ruleClause)
			}
		case "DoUpdates":
			c.doUpdates(v, t)
		default:
			c.refuse(v, ruleClause)
			return
		}
	}
	_, nothing := fields["DoNothing"]
	_, updates := fields["DoUpdates"]
	if target != 1 || nothing == updates {
		c.refuse(e, ruleClause)
	}
}

// columnNames は、e が、t の列の名前を atLeast 個以上並べたものであることを調べます。
func (c *checker) columnNames(e ast.Expr, t *table, atLeast int) {
	l, ok := ast.Unparen(e).(*ast.CompositeLit)
	if !ok {
		c.refuse(e, ruleClause)
		return
	}
	if len(l.Elts) < atLeast {
		c.report(l.Pos(), ruleEmpty, "列の並びが空")
	}
	for _, el := range l.Elts {
		f, ok := c.literal(el, "Column")
		if !ok || len(f) != 1 || f["Name"] == nil {
			c.refuse(el, ruleClause)
			continue
		}
		c.named(f["Name"], t)
	}
}

// returning は、Returning の受け取り先が t のモデルで、名前が t の列であることを調べます。
func (c *checker) returning(args []ast.Expr, t *table) {
	c.walkAll(args[:1])
	if t == nil {
		return
	}
	p, ok := types.Unalias(c.typeOf(args[0])).(*types.Pointer)
	if !ok || p.Elem().Underlying() != types.Type(t.model) {
		c.report(args[0].Pos(), ruleValueType, t.name+" のモデルでない: "+types.ExprString(args[0]))
	}
	for _, name := range args[1:] {
		c.named(name, t)
	}
}

// named は、e の文字列が指す t の列を返します。
func (c *checker) named(e ast.Expr, t *table) *column {
	if t == nil {
		return nil
	}
	name, _ := c.text(e)
	col := t.columns[name]
	if col == nil {
		c.report(e.Pos(), ruleColumn, t.name+" の列でない: "+types.ExprString(e))
	}
	return col
}

func (c *checker) doUpdates(e ast.Expr, t *table) {
	l := c.assignments(e)
	if l == nil {
		c.refuse(e, ruleClause)
		return
	}
	if len(l.Elts) == 0 {
		c.report(l.Pos(), ruleEmpty, "衝突したときに更新する列が無い")
	}
	for _, el := range l.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			c.update(kv.Key, kv.Value, t)
		}
	}
}

// assignments は、e が clause.Assignments にその場で書いた map を渡す形なら、その map を返します。
func (c *checker) assignments(e ast.Expr) *ast.CompositeLit {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil
	}
	if fn := c.function(call); !isIn(fn, clausePath) || fn.Name() != "Assignments" {
		return nil
	}
	l, _ := ast.Unparen(call.Args[0]).(*ast.CompositeLit)
	return l
}

func (c *checker) update(name, v ast.Expr, t *table) {
	col := c.named(name, t)
	if col == nil {
		return
	}
	source := c.excludedColumn(v, t)
	if source == nil && !c.touches(v, fieldPath) {
		if call, ok := ast.Unparen(v).(*ast.CallExpr); c.info.Types[v].Value != nil && (!ok || !c.info.Types[call.Fun].IsType()) {
			c.report(v.Pos(), ruleValueType, "any へ渡す定数を、型への変換の形で書いていない")
		} else {
			c.value(v, col)
		}
		return
	}
	if source == nil {
		db, from, ok := c.expression(v)
		if !ok {
			return
		}
		if source = from; from == nil {
			source = &column{table: t, db: db}
		}
	}
	switch {
	case source.table != t:
		c.op.forget(v)
		c.report(v.Pos(), ruleTable, t.name+" の更新に "+source.table.name+" の列を使っている")
	case source.db != col.db:
		c.report(v.Pos(), ruleColType, col.db+" の列に "+source.db)
	}
}

// excludedColumn は、v が、入れようとした行の列を指す形なら、その列を返します。
func (c *checker) excludedColumn(v ast.Expr, t *table) *column {
	f, ok := c.literal(v, "Column")
	if !ok || len(f) != 2 || f["Name"] == nil {
		return nil
	}
	if from, _ := c.text(f["Table"]); from != excluded {
		return nil
	}
	return c.named(f["Name"], t)
}

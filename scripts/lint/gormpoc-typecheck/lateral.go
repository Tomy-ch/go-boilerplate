package main

import (
	"go/ast"
	"go/constant"
	"go/types"
	"slices"
)

const joinLateral = "JoinLateral"

var clauseParts = map[string]*clausePart{
	"lateral": {
		texts: []string{"JOIN LATERAL", "INNER JOIN LATERAL (", ") AS ", " ON TRUE"},
		calls: []string{"Alias", "Name", "UnderlyingDB", "AddClause", "WriteString", "WriteQuoted", "AddVar", "slices.Clip"},
	},
	"union": {
		texts: []string{"UNION", "UNION "},
		calls: []string{"Name", "UnderlyingDB", "AddError", "WriteString", "AddVar"},
	},
	"byColumn": {
		texts: []string{
			"INSERT BY COLUMN", " SELECT ", ",", " FROM UNNEST(", ") AS i ",
			"uuid", "smallint", "bigint", "numeric", "timestamp with time zone",
			"::uuid[]", "::smallint[]", "::bigint[]", "::numeric[]", "::timestamptz[]",
		},
		calls: []string{"Name", "AddError", "WriteString", "WriteQuoted", "AddVar", "LookUpField"},
	},
	"subquery": {
		calls: []string{"AddError", "WriteString", "Session", "Callback", "Query", "Execute", "Len", "String", "slices.Clone"},
	},
	"valueFrom": {
		texts: []string{"VALUE FROM", "(?)"},
		calls: []string{"ColumnName", "String", "UnderlyingDB", "Name", "AddError", "Build", "slices.IndexFunc"},
	},
}

type clausePart struct{ texts, calls []string }

func (c *checker) clausePartOf(fn *ast.FuncDecl) *clausePart {
	def, ok := c.info.Defs[fn.Name].(*types.Func)
	if !ok || !c.isExpr(c.pkg) || fn.Body == nil {
		return nil
	}
	var part types.Type
	if recv := def.Signature().Recv(); recv != nil {
		part = deref(recv.Type())
	} else if len(fn.Body.List) == 1 && isNamed(resultOf(def.Signature()), clausePath, "Expression") {
		if r, ok := fn.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
			part = c.typeOf(r.Results[0])
		}
	}
	n, ok := part.(*types.Named)
	if !ok {
		return nil
	}
	return clauseParts[n.Obj().Name()]
}

func (c *checker) clauseDecl(fn *ast.FuncDecl) bool {
	known := c.clausePartOf(fn)
	if known == nil {
		return false
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if assign, ok := n.(*ast.AssignStmt); ok && slices.ContainsFunc(assign.Lhs, c.isExprSQL) {
			c.report(n.Pos(), ruleExpr, "句を返す部品で、clause.Expr の SQL を後から替えている")
		}
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		if v := c.info.Types[e].Value; v != nil && v.Kind() == constant.String && !slices.Contains(known.texts, constant.StringVal(v)) {
			c.report(e.Pos(), ruleExpr, "句を返す部品に書けない文字列")
		}
		if lit, ok := e.(*ast.CompositeLit); ok && isNamed(c.typeOf(lit), clausePath, "Expr") && !c.fixedText(lit) {
			c.report(e.Pos(), ruleExpr, "句を返す部品の clause.Expr の SQL が、決めた文字列でない")
		}
		call, ok := e.(*ast.CallExpr)
		if !ok || c.info.Types[call.Fun].IsBuiltin() || c.info.Types[call.Fun].IsType() && c.isPart(c.typeOf(call.Fun)) {
			return true
		}
		if !c.clauseCall(call, known.calls) {
			c.report(e.Pos(), ruleExpr, "句を返す部品で呼べないもの: "+types.ExprString(call.Fun))
		}
		return true
	})
	return true
}

func (c *checker) isPart(t types.Type) bool {
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() == c.pkg && clauseParts[n.Obj().Name()] != nil
}

func (c *checker) isExprSQL(e ast.Expr) bool {
	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "SQL" {
		return false
	}
	t := c.typeOf(sel.X)
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	return isNamed(t, clausePath, "Expr")
}

func (c *checker) fixedText(lit *ast.CompositeLit) bool {
	return !slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool {
		kv, ok := e.(*ast.KeyValueExpr)
		return !ok || types.ExprString(kv.Key) == "SQL" && c.info.Types[kv.Value].Value == nil
	})
}

// clauseCall は、call が句を返す部品で呼べるものなら真を返します。文字列をそのまま SQL に書く WriteString には、定数か、GORM が組んだ SQL だけを渡せます。
func (c *checker) clauseCall(call *ast.CallExpr, calls []string) bool {
	called := c.function(call)
	if isIn(called, "slices") {
		return slices.Contains(calls, "slices."+called.Name())
	}
	if called == nil || called.Signature().Recv() == nil || !slices.Contains(calls, called.Name()) {
		return false
	}
	if n, ok := deref(called.Signature().Recv().Type()).(*types.Named); ok && n.Obj().Pkg() == c.pkg {
		return false
	}
	switch called.Name() {
	case "WriteString":
		return c.info.Types[call.Args[0]].Value != nil || c.isBuiltSQL(call.Args[0])
	case "AddClause":
		return isClause(c.typeOf(call.Args[0]), "From")
	}
	return true
}

// isBuiltSQL は、e が、GORM の文の SQL.String() かを返します。
func (c *checker) isBuiltSQL(e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	method, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || method.Sel.Name != "String" {
		return false
	}
	sql, ok := ast.Unparen(method.X).(*ast.SelectorExpr)
	return ok && sql.Sel.Name == "SQL" && isNamed(deref(c.typeOf(sql.X)), gormPath, "Statement")
}

// exprPart は、e が daoexpr の name の呼び出しなら、その呼び出しを返します。
func (c *checker) exprPart(e ast.Expr, name string) *ast.CallExpr {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return nil
	}
	if fn := c.function(call); fn == nil || !c.isExpr(fn.Pkg()) || fn.Name() != name {
		return nil
	}
	return call
}

func (c *checker) lateral(e ast.Expr) bool {
	call := c.exprPart(e, joinLateral)
	if call == nil {
		return false
	}
	from := len(c.op.used)
	sub := c.subquery(call.Args[0])
	c.ownColumns(call.Args[0], sub)
	if sub != nil && (sub.hasPart || sub.locked || sub.nested) {
		c.report(e.Pos(), ruleClause, "JoinLateral の副問い合わせに、部品の関数か行のロックがある")
	}
	for _, u := range c.op.used[from:] {
		if slices.Contains(c.op.left, u.name) {
			c.report(u.at, ruleLeftJoin, "LeftJoin した表の列を JoinLateral で使うと、右に行の無い左の行が消える: "+u.name)
		}
	}
	c.checkJoined(from)
	t := c.tableRef(call.Args[1])
	if t == nil || c.usageOf(call.Args[1], t).name == t.db {
		c.refuse(call.Args[1], rulePosition)
		return true
	}
	if sub != nil && (len(sub.selected) != 1 || sub.selected[0].col != nil || sub.selected[0].table != t) {
		c.report(e.Pos(), ruleScan, "JoinLateral の副問い合わせが、行を受ける表の ALL だけを選んでいない")
	}
	if c.op.locked {
		c.report(e.Pos(), ruleClause, "JoinLateral を、行のロックと一緒に使っている")
	}
	c.joined(call.Args[1], t)
	c.op.lateral = append(c.op.lateral, c.usageOf(call.Args[1], t).name)
	return true
}

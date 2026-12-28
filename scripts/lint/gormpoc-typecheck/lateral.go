package main

import (
	"go/ast"
	"go/constant"
	"go/types"
	"slices"
)

const joinLateral = "JoinLateral"

var (
	// clauseParts は、daoexpr の、句を返す部品の型と、その中に書ける文字列です。
	clauseParts = map[string][]string{
		"lateral": {"JOIN LATERAL", "INNER JOIN LATERAL (", ") AS ", " ON TRUE"},
	}
	// clauseCalls は、句を返す部品の中で呼べる、GORM のメソッドです。
	clauseCalls = []string{"Alias", "Name", "UnderlyingDB", "AddClause", "WriteString", "WriteQuoted", "AddVar"}
)

// clauseTexts は、fn が句を返す部品の関数かメソッドなら、中に書ける文字列を返します。
func (c *checker) clauseTexts(fn *ast.FuncDecl) []string {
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

// clauseDecl は、fn が句を返す部品の関数かメソッドなら真を返し、中の文字列と GORM の呼び出しを調べます。
func (c *checker) clauseDecl(fn *ast.FuncDecl) bool {
	texts := c.clauseTexts(fn)
	if texts == nil {
		return false
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		if v := c.info.Types[e].Value; v != nil && v.Kind() == constant.String && !slices.Contains(texts, constant.StringVal(v)) {
			c.report(e.Pos(), ruleExpr, "句を返す部品に書けない文字列")
		}
		call, ok := e.(*ast.CallExpr)
		if !ok || c.info.Types[call.Fun].IsBuiltin() {
			return true
		}
		if called := c.function(call); called == nil || !slices.Contains(clauseCalls, called.Name()) {
			c.report(e.Pos(), ruleExpr, "句を返す部品で呼べないもの: "+types.ExprString(call.Fun))
		}
		return true
	})
	return true
}

// lateral は、e が daoexpr.JoinLateral の呼び出しなら真を返し、副問い合わせと、行を受ける別名を調べます。
func (c *checker) lateral(e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	fn := c.function(call)
	if fn == nil || !c.isExpr(fn.Pkg()) || fn.Name() != joinLateral {
		return false
	}
	from := len(c.op.used)
	sub := c.subquery(call.Args[0])
	if sub != nil && (sub.hasPart || slices.Contains(sub.steps, "Limit") && len(sub.ordered) == 0) {
		c.report(e.Pos(), ruleLimit, "JoinLateral の副問い合わせに、部品の関数か、Order の無い Limit がある")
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

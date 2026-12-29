package main

import (
	"go/ast"
	"slices"
)

const ruleValueFrom = "value-from"

type valueSource struct {
	col *column
	sub *operation
}

// valueFrom は、e が daoexpr.ValueFrom の呼び出しなら真を返し、t の列と、値を選ぶ問い合わせを調べます。
func (c *checker) valueFrom(e ast.Expr, t *table) bool {
	call := c.exprPart(e, "ValueFrom")
	if call == nil {
		return false
	}
	v := &valueSource{col: c.assigned(call.Args[0], t, false), sub: c.detached(call.Args[1], ruleValueFrom)}
	c.oneValue(call.Args[1], v.sub, v.col)
	c.op.valued = v
	return true
}

// finishValueFrom は、ValueFrom のある操作が、その列を書いていない 1 行の Create で終わるかを調べます。
func (c *checker) finishValueFrom(name *ast.Ident) {
	v := c.op.valued
	if v == nil || v.sub == nil || v.col == nil {
		return
	}
	if name.Name != "Create" || c.op.clauses != 1 || !v.sub.plain(0) {
		c.report(name.Pos(), ruleValueFrom, "ValueFrom を、Create のほかか、ほかの句と一緒に使っているか、値を選ぶ問い合わせが、1 回の Select と Where だけでない")
	}
}

// createdFrom は、ValueFrom のある Create が、リテラルの分かる 1 行だけを登録し、値を選ぶ列を書きも外しもしないかを調べます。
func (c *checker) createdFrom(call *ast.CallExpr, t *table) {
	v := c.op.valued
	if v == nil || v.col == nil || len(call.Args) == 0 {
		return
	}
	lit := c.rowLiteral(call.Args[0])
	if len(call.Args) > 1 || call.Ellipsis.IsValid() || lit == nil ||
		slices.Contains(c.writtenFields(lit, t), v.col.field) || slices.Contains(c.op.omitted, v.col) {
		c.report(call.Args[0].Pos(), ruleValueFrom, "ValueFrom の Create に、1 行のリテラルのほかを渡しているか、"+v.col.name+" を書いているか外している")
	}
}

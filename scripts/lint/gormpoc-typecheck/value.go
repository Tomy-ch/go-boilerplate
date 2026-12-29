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
	if c.op.outer != nil {
		c.report(e.Pos(), ruleValueFrom, "ValueFrom を、副問い合わせに書いている")
	}
	v := &valueSource{col: c.assigned(call.Args[0], t, false), sub: c.detached(call.Args[1], ruleValueFrom)}
	c.oneValue(call.Args[1], v.sub, v.col)
	c.op.valued = v
	return true
}

func (c *checker) finishValueFrom(name *ast.Ident) {
	v := c.op.valued
	if v == nil || v.sub == nil || v.col == nil {
		return
	}
	if !c.op.insertsWith(name) || !v.sub.plain(0) || len(v.sub.open) > 0 {
		c.report(name.Pos(), ruleValueFrom, "ValueFrom を、Create のほかか、Omit のほかのメソッドか句と一緒に使っているか、値を選ぶ問い合わせが、1 回の Select と Where だけでないか、外側の列を使わない Exists で絞っている")
	}
}

func (o *operation) insertsWith(name *ast.Ident) bool {
	return name.Name == "Create" && o.clauses == 1 && !slices.ContainsFunc(o.steps, func(s string) bool { return s != "Clauses" && s != "Omit" })
}

// createdFrom は、ValueFrom の Create を調べます。変数の行は、後から列に代入しても分からないので断ります。
func (c *checker) createdFrom(call *ast.CallExpr, t *table) {
	v := c.op.valued
	if v == nil || v.col == nil || len(call.Args) == 0 {
		return
	}
	lit, ok := pointee(call.Args[0]).(*ast.CompositeLit)
	if ok && len(call.Args) == 1 && !call.Ellipsis.IsValid() && !slices.Contains(c.op.omitted, v.col) {
		written := c.writtenFields(lit, t)
		if len(written) == len(lit.Elts) && !slices.Contains(written, v.col.field) {
			return
		}
	}
	c.report(call.Args[0].Pos(), ruleValueFrom, "ValueFrom の Create に、その場に項目の名前を付けて書いた 1 行のほかを渡しているか、"+v.col.name+" を書いているか外している")
}

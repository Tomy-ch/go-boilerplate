package main

import (
	"go/ast"
	"slices"
)

const ruleUnion = "union"

type united struct {
	at  ast.Expr
	sub *operation
}

func (c *checker) union(e ast.Expr) bool {
	call := c.exprPart(e, "Union")
	if call == nil {
		return false
	}
	if c.search || c.op.outer != nil || !slices.Contains(c.op.steps, "Where") {
		c.report(e.Pos(), ruleUnion, "Union を、検索のあるファイルか副問い合わせに書いているか、Where より前に書いている")
	}
	c.op.union = &united{at: call.Args[0], sub: c.detached(call.Args[0], ruleUnion)}
	return true
}

// detached は、部品に渡した問い合わせ e を、外側の表を使えない独立したものとして読みます。
func (c *checker) detached(e ast.Expr, rule string) *operation {
	outer := *c.op
	sub := c.subquery(e)
	for _, u := range c.op.used[len(outer.used):] {
		c.report(u.at, rule, "部品に渡した問い合わせで、外側の表を使っている: "+u.name)
	}
	*c.op = outer
	return sub
}

// plain は、o が、部品に渡せる、1 回の Select と Where だけの操作かを返します。clauses は、書いてよい Clauses の数です。
// 中の副問い合わせで部品の関数か行のロックを使うと断るのは、その組み立てのエラーを GORM が捨て、誤った文を送り得るからです。
func (o *operation) plain(clauses int) bool {
	counts := map[string]int{}
	for _, s := range o.steps {
		counts[s]++
	}
	return !o.nested && counts["Select"] == 1 && counts["Clauses"] == clauses && counts["Select"]+counts["Where"]+clauses == len(o.steps)
}

// finishUnion は、Union の両側が、Where で絞った 1 つの列を選ぶだけで、Scan で終わるかを調べます。
func (c *checker) finishUnion(name *ast.Ident) {
	if c.op.union == nil || c.op.union.sub == nil {
		return
	}
	at, sub := c.op.union.at, c.op.union.sub
	if name.Name != scanMethod || c.op.clauses != 1 || !c.op.plain(1) || !sub.plain(0) {
		c.report(name.Pos(), ruleUnion, "Union を、1 回の Select と Where のほかと一緒に使っているか、2 回使っているか、中に行のロックがあるか、Scan のほかで終えている")
	}
	if len(c.op.selected) != 1 || c.op.selected[0].col == nil || c.op.selected[0].result != nil || c.op.loose {
		c.report(name.Pos(), ruleUnion, "Union のある操作が、Select で列を 1 つだけ選んでいないか、Where に空になり得る部品の関数を使っている")
		return
	}
	if from := c.oneValue(at, sub, c.op.selected[0].col); from != nil && isNullable(from) {
		c.report(at.Pos(), ruleNil, "Union に渡した問い合わせが、NULL になり得る "+from.name+" を選んでいる")
	}
}

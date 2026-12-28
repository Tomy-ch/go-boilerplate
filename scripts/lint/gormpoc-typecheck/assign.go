package main

import (
	"go/ast"
	"go/types"
	"slices"
)

const (
	nullSetter = "ValueOrNull"
	ruleLimit  = "limit"
)

// assigned は、更新する列 e を返します。t の列でないか、DB が値を決める列なら、違反にして nil を返します。t が nil なら、表は照合しません。
// SET の左辺には表の名前が出ないので、t の列が右辺にも出る代入だけ、結合した表との照合に残します。
func (c *checker) assigned(e ast.Expr, t *table, onRight bool) *column {
	col := c.wantColumn(e)
	if col == nil {
		return nil
	}
	if col.table != t || !onRight {
		c.op.forget(e)
	}
	if t != nil && col.table != t {
		c.report(e.Pos(), ruleTable, t.name+" の操作で "+col.table.name+" の列を更新している")
		return nil
	}
	if col.readOnly {
		c.report(e.Pos(), ruleMethod, col.name+" は DB が値を決める列")
		return nil
	}
	return col
}

func (c *checker) wantNullable(e ast.Expr, col *column) {
	if _, ok := types.Unalias(col.model).(*types.Pointer); !ok {
		c.report(e.Pos(), ruleNil, col.name+" は NULL を入れられない列")
	}
}

// valueOrNull は、e が daoexpr.ValueOrNull の呼び出しなら真を返し、列と値を調べます。
func (c *checker) valueOrNull(e ast.Expr, t *table) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	fn := c.function(call)
	if fn == nil || !c.isExpr(fn.Pkg()) || fn.Name() != nullSetter {
		return false
	}
	if col := c.assigned(call.Args[0], t, false); col != nil {
		c.wantNullable(call.Args[0], col)
		c.value(call.Args[1], col)
	}
	return true
}

// setSubquery は、e が、呼び出しの結果に続けた GORM Gen の Set なら、違反があっても真を返します。
// 許すのは、更新する表の Columns(列).Set(副問い合わせ) だけです。
func (c *checker) setSubquery(e ast.Expr, t *table) bool {
	s, column, sub := c.columnsCall(e, "Set")
	if s == nil {
		return false
	}
	if column == nil || c.tableRef(s.X) != t {
		c.refuse(s, rulePosition)
		return true
	}
	col := c.assigned(column, t, false)
	c.oneValue(sub, c.subquery(sub), col)
	return true
}

// inSubquery は、e が、呼び出しの結果に続けた GORM Gen の In なら、違反があっても真を返します。
// 許すのは、列の表の Columns(列).In(副問い合わせ) だけです。
func (c *checker) inSubquery(e ast.Expr) bool {
	s, column, sub := c.columnsCall(e, "In")
	if s == nil {
		return false
	}
	if column == nil {
		c.refuse(s, rulePosition)
		return true
	}
	col := c.wantColumn(column)
	if col != nil && c.tableRef(s.X) != col.table {
		c.report(s.Pos(), ruleTable, col.table.name+" の列を、別の表の Columns に渡している")
	}
	inner := c.subquery(sub)
	c.ownColumns(sub, inner)
	c.keepOpen(sub, inner)
	if from := c.oneValue(sub, inner, col); from != nil {
		if isNullable(from) {
			c.report(sub.Pos(), ruleNil, "In の副問い合わせが、NULL になり得る "+from.name+" を選んでいる")
		}
	}
	return true
}

// keepOpen は、副問い合わせ e の条件が、部品の関数だけで空になり得るなら、書き込みで断るために覚えます。
func (c *checker) keepOpen(e ast.Expr, sub *operation) {
	if sub != nil && sub.loose {
		sub.loose = false
		c.op.open = append(c.op.open, e)
	}
}

// ownColumns は、In の副問い合わせ e の Select と Order が、その中の表の列だけを使い、Limit に Order があるかを調べます。
func (c *checker) ownColumns(e ast.Expr, sub *operation) {
	if sub == nil {
		return
	}
	if sub.partOrder || slices.Contains(sub.steps, "Limit") && len(sub.ordered) == 0 {
		c.report(e.Pos(), ruleLimit, "In の副問い合わせに、並びの部品の関数か、Order の無い Limit がある")
	}
	own := slices.Clone(sub.ordered)
	for _, s := range sub.selected {
		own = append(own, s.at)
	}
	for _, at := range own {
		// 副問い合わせの中の表に無い列は、checkJoined が、書いた場所のまま外側の used へ渡している。
		if slices.ContainsFunc(c.op.used, func(u usage) bool { return within(u.at, at) }) {
			c.report(at.Pos(), ruleTable, "In の副問い合わせの Select か Order に、外側の表の列がある")
		}
	}
}

// columnsCall は、e が Columns(...).method(副問い合わせ) なら、Columns を選ぶ式と、列と、副問い合わせを返します。
// 列が 1 つでないか、Columns のほかの結果に続けていれば、列は nil です。
func (c *checker) columnsCall(e ast.Expr, method string) (*ast.SelectorExpr, ast.Expr, ast.Expr) {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !isIn(c.function(call), genPath) {
		return nil, nil, nil
	}
	columns, name := receiver(call)
	if columns == nil || name != method {
		return nil, nil, nil
	}
	s, ok := ast.Unparen(columns.Fun).(*ast.SelectorExpr)
	if !ok {
		return nil, nil, nil
	}
	if s.Sel.Name != "Columns" || len(columns.Args) != 1 {
		return s, nil, call.Args[0]
	}
	return s, columns.Args[0], call.Args[0]
}

// oneValue は、sub として読んだ副問い合わせ e が、行を絞り、col と同じ型の列を 1 つだけ選ぶかを調べ、選んだ列を返します。
func (c *checker) oneValue(e ast.Expr, sub *operation, col *column) *column {
	if col == nil || sub == nil {
		return nil
	}
	if !slices.Contains(sub.steps, "Where") || sub.loose {
		c.report(e.Pos(), ruleEmpty, "値にする副問い合わせに Where が無いか、そこに空になり得る部品の関数を使っている")
	}
	if len(sub.selected) != 1 || sub.selected[0].col == nil {
		c.report(e.Pos(), ruleScan, "値にする副問い合わせが、Select で列を 1 つだけ選んでいない")
		return nil
	}
	from := sub.selected[0].col
	if from.db != col.db {
		c.report(e.Pos(), ruleColType, col.db+" の列に "+from.db)
	}
	return from
}

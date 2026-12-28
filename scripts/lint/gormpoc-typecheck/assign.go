package main

import (
	"go/ast"
	"go/types"
	"slices"
)

// nullSetter は、値か NULL を代入する daoexpr の関数の名前です。
const nullSetter = "ValueOrNull"

// assigned は、更新する列 e を返します。t の列でなければ、違反にして nil を返します。
// SET の左辺には表の名前が出ないので、右辺にも列が出る代入のほかは、結合した表との照合から外します。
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

// setSubquery は、e が 列の表.Columns(列).Set(副問い合わせ) なら真を返し、列と副問い合わせを調べます。
func (c *checker) setSubquery(e ast.Expr, t *table) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !isIn(c.function(call), genPath) {
		return false
	}
	columns, name := receiver(call)
	if columns == nil || name != "Set" {
		return false
	}
	s, ok := ast.Unparen(columns.Fun).(*ast.SelectorExpr)
	if !ok || s.Sel.Name != "Columns" || c.tableRef(s.X) == nil || len(columns.Args) != 1 {
		c.refuse(columns, rulePosition)
		return true
	}
	col := c.assigned(columns.Args[0], t, false)
	sub := c.subquery(call.Args[0])
	if col == nil || sub == nil {
		return true
	}
	if !slices.Contains(sub.steps, "Where") {
		c.report(call.Args[0].Pos(), ruleEmpty, "代入する副問い合わせに Where が無い")
	}
	if len(sub.selected) != 1 || sub.selected[0].col == nil {
		c.report(call.Args[0].Pos(), ruleScan, "代入する副問い合わせが、Select で列を 1 つだけ選んでいない")
	} else if from := sub.selected[0].col; from.db != col.db {
		c.report(call.Args[0].Pos(), ruleColType, col.db+" の列に "+from.db)
	}
	return true
}

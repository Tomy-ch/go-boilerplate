package main

import (
	"go/ast"
	"go/constant"
	"go/types"
	"regexp"
	"slices"
	"strings"
)

const (
	exprDir = "/daoexpr"
	// sampleDir は、部品の試験だけが使う、見本の表のパッケージの、daoexpr からの場所です。
	sampleDir = "/internal/sample"
	ruleExpr  = "expr"
)

var (
	// word は、部品の SQL に書いてよい文字列の定数に一致します。接頭辞のあるものには一致しません。
	word = regexp.MustCompile(`(^|[^\pL\pN_&'])'[a-z_]+'`)
	// lowercase は、SQL に直接書く値に使ってよい文字だけの文字列に一致します。
	lowercase = regexp.MustCompile(`^[a-z_]+$`)
	// qualified は、SQL の中の、表の名前を付けた列に一致します。
	qualified = regexp.MustCompile(`[\pL_]\w*\s*\.`)
)

// exprCall は、e が daoexpr の条件の関数の呼び出しなら真を返し、渡した列と値を調べます。
func (c *checker) exprCall(e ast.Expr) bool {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return false
	}
	fn := c.function(call)
	if fn == nil || !c.isExpr(fn.Pkg()) || !isNamed(resultOf(fn.Signature()), fieldPath, "Expr") {
		return false
	}
	params := fn.Signature().Params()
	if fn.Signature().Variadic() || params.Len() != len(call.Args) {
		c.refuse(call, rulePosition)
		return true
	}
	for i, a := range call.Args {
		if !c.belongs(params.At(i).Type(), valuePaths) {
			c.exprValue(a)
			continue
		}
		c.exprColumn(a, fn.Signature(), params.At(i).Type())
	}
	return true
}

// exprValue は、部品に渡す値 e を調べます。SQL に直接書く値は、英小文字と _ だけの定数です。
func (c *checker) exprValue(e ast.Expr) {
	v := c.info.Types[e]
	if v.IsNil() {
		c.report(e.Pos(), ruleNil, "型の無い nil を渡している")
	}
	if c.isInlined(v.Type) && (v.Value == nil || !lowercase.MatchString(constant.StringVal(v.Value))) {
		c.refuse(e, ruleExpr)
	}
	c.walk(e)
}

// exprColumn は、型 sig の部品の、型 t の引数に渡す列 e を調べます。SQL に直接書く値と比べてよい列は outbox.status だけです。
func (c *checker) exprColumn(e ast.Expr, sig *types.Signature, t types.Type) {
	col := c.wantColumn(e)
	if col == nil {
		return
	}
	if isNamed(t, fieldPath, "Chars") && !slices.Contains(texts, col.db) {
		c.report(e.Pos(), ruleColType, col.db+" の列")
	}
	inlines := slices.ContainsFunc(slices.Collect(sig.Params().Variables()), func(v *types.Var) bool { return c.isInlined(v.Type()) })
	if inlines && (col.table.db != "outbox" || col.name != "status") {
		c.report(e.Pos(), ruleExpr, "SQL に直接書く値と比べてよい列でない: "+col.table.db+"."+col.name)
	}
}

// isInlined は、t が、SQL に直接書く値のための、daoexpr の公開しない文字列の型かを返します。
func (c *checker) isInlined(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Exported() || !c.isExpr(n.Obj().Pkg()) {
		return false
	}
	b, ok := n.Underlying().(*types.Basic)
	return ok && b.Kind() == types.String
}

// isExpr は、p が daoexpr かを返します。テストと一緒に型検査したパッケージの名前には、後ろに印が付きます。
func (c *checker) isExpr(p *types.Package) bool {
	if c.expr == "" || p == nil {
		return false
	}
	name, _, _ := strings.Cut(p.Path(), " [")
	return name == c.expr
}

func resultOf(sig *types.Signature) types.Type {
	if sig.Results().Len() != 1 {
		return types.Typ[types.Invalid]
	}
	return sig.Results().At(0).Type()
}

// exprDecl は、fn が daoexpr の、式を返す関数なら真を返し、中身を調べます。ValueOrNull の中身は調べません。
// ほかの関数の中身は、固定の SQL（直接書く値を 1 つはさめる）と、引数の列と値だけを渡す field.NewUnsafeFieldRaw を返す 1 文だけです。
func (c *checker) exprDecl(fn *ast.FuncDecl) bool {
	def, ok := c.info.Defs[fn.Name].(*types.Func)
	if !ok || !c.isExpr(c.pkg) || !c.belongs(def.Signature().Results(), valuePaths) {
		return false
	}
	if def.Name() == nullSetter {
		return true
	}
	sig := def.Signature()
	call := c.exprBody(fn)
	if call == nil || sig.Recv() != nil || !sameElement(sig) || sig.Variadic() || sig.Results().Len() != 1 {
		c.report(fn.Pos(), ruleExpr, "式を返す関数が、NewUnsafeFieldRaw を返す 1 文だけの関数でないか、値の型を列の型引数に合わせていない")
		return true
	}
	sql := c.exprSQL(call.Args[0], sig.Params())
	sql = word.ReplaceAllString(sql, "$1 _ ")
	args := call.Args[1:]
	if strings.TrimSpace(sql) == "" || strings.ContainsAny(sql, "$@;\\\"'`") || strings.Contains(sql, "--") || strings.Contains(sql, "/*") ||
		qualified.MatchString(sql) || strings.Count(sql, "?") != len(args) || call.Ellipsis.IsValid() {
		c.report(call.Args[0].Pos(), ruleExpr, "SQL が固定の文字列でないか、書けない文字があるか、? の数が引数と合わない")
	}
	if isSum(resultOf(sig)) && !c.sumDecl(sig, sql, args) {
		c.report(call.Args[0].Pos(), ruleExpr, "field.Field を返す部品が、許した合計の形でない")
	}
	for _, a := range args {
		if !c.exprArg(a, sig.Params()) {
			c.refuse(a, ruleExpr)
		}
	}
	return true
}

// exprSQL は、直接書く値を仮の語に替えた、検査のための SQL を返します。許した形でなければ、空の文字列を返します。
func (c *checker) exprSQL(e ast.Expr, params *types.Tuple) string {
	if sql, ok := c.text(e); ok {
		return sql
	}
	outer, ok := ast.Unparen(e).(*ast.BinaryExpr)
	if !ok {
		return ""
	}
	inner, ok := ast.Unparen(outer.X).(*ast.BinaryExpr)
	if !ok {
		return ""
	}
	before, _ := c.text(inner.X)
	after, _ := c.text(outer.Y)
	call, ok := ast.Unparen(inner.Y).(*ast.CallExpr)
	if !ok || !c.info.Types[call.Fun].IsType() || !c.isInlined(c.typeOf(call.Args[0])) || !c.isParam(call.Args[0], params) ||
		!strings.HasSuffix(before, "'") || !strings.HasPrefix(after, "'") {
		return ""
	}
	return before + "value" + after
}

func (c *checker) isParam(e ast.Expr, params *types.Tuple) bool {
	v, ok := c.object(e).(*types.Var)
	return ok && slices.Contains(slices.Collect(params.Variables()), v)
}

func (c *checker) exprBody(fn *ast.FuncDecl) *ast.CallExpr {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return nil
	}
	r, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(r.Results) != 1 {
		return nil
	}
	call, name := c.fieldFunction(r.Results[0])
	if name != "NewUnsafeFieldRaw" {
		return nil
	}
	return call
}

// exprArg は、e を field.NewUnsafeFieldRaw の SQL に渡す引数として許せるかを返します。
func (c *checker) exprArg(e ast.Expr, params *types.Tuple) bool {
	inner, column := ast.Unparen(e), false
	if call, ok := inner.(*ast.CallExpr); ok && len(call.Args) == 1 && c.info.Types[call.Fun].IsType() {
		if n, ok := c.typeOf(e).(*types.Named); !ok || n.Obj().Pkg() != c.pkg {
			return false
		}
		inner = call.Args[0]
	} else if call, s := c.columnCall(inner); call != nil && s.Sel.Name == "RawExpr" {
		inner, column = s.X, true
	}
	v, ok := c.object(inner).(*types.Var)
	if !ok || !slices.Contains(slices.Collect(params.Variables()), v) || column != c.belongs(v.Type(), valuePaths) {
		return false
	}
	if column {
		return !types.IsInterface(v.Type()) || isTypedColumn(v.Type())
	}
	return c.fixedArg(inner) == "" && !c.buildsSQL(e) && !spreads(c.typeOf(e))
}

// sameElement は、sig に型引数が無いか、1 つだけで、列のほかの引数がどれもその型の並びかを返します。
func sameElement(sig *types.Signature) bool {
	if sig.TypeParams().Len() == 0 {
		return true
	}
	list := types.NewSlice(sig.TypeParams().At(0))
	return sig.TypeParams().Len() == 1 && !slices.ContainsFunc(slices.Collect(sig.Params().Variables()), func(v *types.Var) bool {
		return !isTypedColumn(v.Type()) && !types.Identical(v.Type(), list)
	})
}

func isTypedColumn(t types.Type) bool {
	i, ok := types.Unalias(t).(*types.Interface)
	if !ok || i.NumEmbeddeds() != 1 || !isNamed(i.EmbeddedType(0), fieldPath, "Expr") ||
		i.NumExplicitMethods() != 1 || i.ExplicitMethod(0).Name() != "Eq" {
		return false
	}
	eq := i.ExplicitMethod(0).Signature()
	if eq.Params().Len() != 1 || !isNamed(resultOf(eq), fieldPath, "Expr") {
		return false
	}
	_, ok = eq.Params().At(0).Type().(*types.TypeParam)
	return ok
}

// sampled は、call が見本の表の関数の呼び出しなら真を返します。引数には、見本の表の列に使う部品をそのまま書けます。
func (c *checker) sampled(call *ast.CallExpr) bool {
	if c.expr == "" || !isIn(c.function(call), c.expr+sampleDir) {
		return false
	}
	for _, a := range call.Args {
		part, ok := ast.Unparen(a).(*ast.CallExpr)
		if !ok || c.function(part) == nil || !c.isExpr(c.function(part).Pkg()) {
			c.walk(a)
			continue
		}
		for _, v := range part.Args {
			if col, ok := c.object(v).(*types.Var); !ok || col.Pkg() == nil || col.Pkg().Path() != c.expr+sampleDir {
				c.exprValue(v)
			}
		}
	}
	return true
}

// buildsSQL は、e の型かそのポインタに、SQL の生成に使われる名前のメソッドがあるかを返します。
func (c *checker) buildsSQL(e ast.Expr) bool {
	methods := types.NewMethodSet(types.NewPointer(deref(c.typeOf(e))))
	return slices.ContainsFunc([]string{"Build", "GormValue", "MergeClause"}, func(name string) bool { return methods.Lookup(c.pkg, name) != nil })
}

// spreads は、GORM が t の値を要素ごとの引数に開き得るかを返します。driver.Valuer の値は開きません。
func spreads(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Slice, *types.Array:
		m := types.NewMethodSet(t).Lookup(nil, "Value")
		if m == nil {
			return true
		}
		sig, ok := m.Type().(*types.Signature)
		return !ok || sig.Params().Len() != 0 || sig.Results().Len() != 2 ||
			!isNamed(sig.Results().At(0).Type(), "database/sql/driver", "Value") ||
			!types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
	default:
	}
	return false
}

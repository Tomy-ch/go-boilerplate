package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	pgxPath = "github.com/jackc/pgx/"

	ruleFixed  = "fixed-sql"
	errorField = "Error"
	testFile   = "_test.go"
)

// rewriters は、引数の型にあると、GORM か pgx が送る SQL を変えるメソッドです。
var rewriters = []string{"Build", "GormValue", "ModifyStatement", "RewriteQuery"}

// fixedUse は、製品のコードで見つけた 1 つの固定の SQL です。
type fixedUse struct {
	violation

	name, sql, function string
}

// fixedText は、固定の SQL として送れない理由を返します。送れるなら空です。args は、渡す引数の数です。
func fixedText(sql string, args int) string {
	if strings.TrimSpace(sql) == "" {
		return "固定の SQL が空で、GORM が別の SQL を作る"
	}
	for _, part := range []string{"?", "@", ";", "--", "/*", "$$", `\`} {
		if strings.Contains(sql, part) {
			return "固定の SQL に書けない文字がある: " + part
		}
	}
	used, ok := placeholders(sql)
	if !ok {
		return "固定の SQL の引用符が閉じていないか、$ の番号の前後に区切りが無い"
	}
	want := make([]int, args)
	for i := range want {
		want[i] = i + 1
	}
	if !slices.Equal(used, want) {
		return fmt.Sprintf("固定の SQL の番号 %v が、引数の数 %d と合わない", used, args)
	}
	return ""
}

// placeholders は、引用符の外にある $ の番号を、重なりを除いて小さい順に返します。番号と読めない $ があるか、引用符が閉じていなければ偽を返します。
func placeholders(sql string) ([]int, bool) {
	var used []int
	var quote, before rune
	for i, r := range sql {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '$':
			digits := sql[i+1:]
			digits = digits[:len(digits)-len(strings.TrimLeft(digits, "0123456789"))]
			n, err := strconv.Atoi(digits)
			after := sql[i+1+len(digits):]
			if err != nil || isPlainName(string(before)) || after != "" && isPlainName(after[:1]) {
				return nil, false
			}
			used = append(used, n)
		}
		before = r
	}
	slices.Sort(used)
	return slices.Compact(used), quote == 0
}

// fixedArg は、e を固定の SQL の引数にできない理由を返します。渡せるなら空です。
func (u *unit) fixedArg(e ast.Expr) string {
	t := u.typeOf(e)
	if types.IsInterface(t) {
		return "引数の型が interface で、渡る値が分からない"
	}
	inner := deref(t)
	if n, ok := inner.(*types.Named); ok && n.Obj().Pkg() != nil {
		path := n.Obj().Pkg().Path() + "/"
		if strings.HasPrefix(path, gormPath+"/") || strings.HasPrefix(path, genPath+"/") || strings.HasPrefix(path, pgxPath) {
			return "引数に、GORM か pgx の型を渡している"
		}
	}
	methods := types.NewMethodSet(types.NewPointer(inner))
	for _, name := range rewriters {
		m := methods.Lookup(nil, name)
		if m != nil && (strings.Contains(m.Type().String(), gormPath) || strings.Contains(m.Type().String(), pgxPath)) {
			return "引数の型が、送る SQL を変えるメソッドを持つ: " + name
		}
	}
	return ""
}

// receiver は、call が x.M(...) で、x も呼び出しなら、x と M を返します。
func receiver(call *ast.CallExpr) (*ast.CallExpr, string) {
	if s, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		if inner, ok := ast.Unparen(s.X).(*ast.CallExpr); ok {
			return inner, s.Sel.Name
		}
	}
	return nil, ""
}

// fixedSQL は、call が driver.Gorm から始まる固定の SQL の形なら、中を調べて真を返します。
// 形は、Raw の後に Scan か Take を続けるものと、Exec だけです。
func (c *checker) fixedSQL(call *ast.CallExpr) bool {
	statement, want := call, "Exec"
	root, method := receiver(call)
	if method == scanMethod || method == "Take" {
		statement, want = root, "Raw"
		root, method = receiver(root)
	}
	if method != want || !c.isDriver(root, "Gorm") || c.op != nil && c.op.inPart {
		return false
	}
	c.operations++
	name := c.nameOf(root.Args[0])
	if name == "" {
		c.report(root.Args[0].Pos(), ruleName, "driver.Gorm に、driver.WithQueryName で固定の名前を付けた ctx を渡していない")
	}
	if statement != call {
		if to, ok := ast.Unparen(call.Args[0]).(*ast.UnaryExpr); !ok || to.Op != token.AND || len(call.Args) != 1 ||
			types.IsInterface(c.typeOf(to.X)) {
			c.report(call.Args[0].Pos(), ruleFixed, "固定の SQL の結果を、&x の形の、interface でない 1 つの変数で受け取っていない")
		}
		c.walkAll(call.Args)
	}
	sql := c.fixedStatement(statement)
	c.walkAll(root.Args)
	if p := c.fset.Position(root.Pos()); name != "" && sql != "" && !strings.HasSuffix(p.Filename, testFile) {
		at := violation{File: filepath.Base(p.Filename), Line: p.Line}
		c.fixed = append(c.fixed, fixedUse{violation: at, name: name, sql: sql, function: c.enclosing(call.Pos())})
	}
	return true
}

// fixedStatement は、Raw か Exec の引数を調べ、SQL の定数の名前を返します。同じパッケージの定数の名前で渡していなければ空です。
func (c *checker) fixedStatement(call *ast.CallExpr) string {
	at, args := call.Args[0], call.Args[1:]
	c.walkAll(args)
	_, plain := ast.Unparen(at).(*ast.Ident)
	sql, ok := c.object(at).(*types.Const)
	if !plain || !ok || sql.Parent() != c.pkg.Scope() {
		c.report(at.Pos(), ruleFixed, "固定の SQL を、同じパッケージの定数の名前で渡していない")
		return ""
	}
	if call.Ellipsis.IsValid() {
		c.report(call.Ellipsis, ruleFixed, "固定の SQL の引数を、一覧の展開で渡している")
		return sql.Name()
	}
	if reason := fixedText(constant.StringVal(sql.Val()), len(args)); reason != "" {
		c.report(at.Pos(), ruleFixed, reason)
	}
	for _, arg := range args {
		if reason := c.fixedArg(arg); reason != "" {
			c.report(arg.Pos(), ruleFixed, reason)
		}
	}
	return sql.Name()
}

// fixedResult は、s が固定の SQL の結果を新しい変数に入れる文かを返し、その変数を覚えます。結果の項目に代入する文は違反にします。
func (c *checker) fixedResult(s *ast.AssignStmt) bool {
	for _, l := range s.Lhs {
		if field, ok := ast.Unparen(l).(*ast.SelectorExpr); ok && c.readsFixed(field) {
			c.report(l.Pos(), ruleFixed, "固定の SQL の結果の "+field.Sel.Name+" に代入している")
			return true
		}
	}
	if s.Tok != token.DEFINE || len(s.Lhs) != 1 || len(s.Rhs) != 1 {
		return false
	}
	id, isName := s.Lhs[0].(*ast.Ident)
	call, isCall := ast.Unparen(s.Rhs[0]).(*ast.CallExpr)
	if !isName || !isCall || !c.fixedSQL(call) {
		return false
	}
	result, read := c.info.Defs[id], false
	c.results[result] = true
	ast.Inspect(c.file, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == errorField && c.isVariable(s.X, result) {
			read = true
		}
		return !read
	})
	if !read {
		c.report(s.Pos(), ruleFixed, "固定の SQL の結果の Error を読んでいない")
	}
	return true
}

// readsFixed は、s が固定の SQL の結果から Error か RowsAffected を読む式なら真を返します。変数に入れずに読めるのは Error だけです。
func (c *checker) readsFixed(s *ast.SelectorExpr) bool {
	if call, ok := ast.Unparen(s.X).(*ast.CallExpr); ok {
		return s.Sel.Name == errorField && c.fixedSQL(call)
	}
	return c.results[c.object(s.X)] && (s.Sel.Name == errorField || s.Sel.Name == "RowsAffected")
}

// enclosing は、at を囲む関数の名前を返します。メソッドなら、型の名前を前に付けます。関数の外なら空です。
func (c *checker) enclosing(at token.Pos) string {
	for _, d := range c.file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || at < fn.Pos() || fn.End() <= at {
			continue
		}
		if fn.Recv != nil {
			if n, ok := deref(c.typeOf(fn.Recv.List[0].Type)).(*types.Named); ok {
				return n.Obj().Name() + "." + fn.Name.Name
			}
		}
		return fn.Name.Name
	}
	return ""
}

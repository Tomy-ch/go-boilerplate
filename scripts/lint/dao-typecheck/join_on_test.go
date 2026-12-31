package main

import (
	"go/ast"
	"go/types"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_checker_checkJoinOn(t *testing.T) {
	t.Parallel()

	const direct = "q.Node.Parent.On(q.Node.ID.Gte(1), q.Node.ID.Lt(10), q.Node.ID.Neq(5), q.Node.ID.Gt(0), q.Node.ID.Lte(9), q.Node.ID.Eq(2))"
	const nested = "daoexpr.RelationPath(q.Node.Next, q.Node.Parent)"
	const predicateHint = "ほかの条件は Preload を使う"
	const positionHint = "WithContext の直後の最初の関連"
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("結合条件の後で親を絞り込む形を許可する",
			joinOnCase("Joins("+direct+", q.Node.Next).Where(q.Node.ID.Eq(2)).Find()", ""))
		t.Run("先読みでは多段経路の末端にNULL検査と集合による絞り込みを付けられる",
			joinOnCase("Preload("+nested+".On(q.Node.ID.IsNull(), q.Node.ID.In(1, 2))).Find()", ""))
		t.Run("条件がない多段の結合は許可する",
			joinOnCase("Joins("+nested+").Find()", ""))
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("値との比較にNULL検査を足した条件を拒否する",
			joinOnCase("Joins(q.Node.Parent.On(q.Node.ID.Eq(1), q.Node.ID.IsNull())).Find()", predicateHint))
		t.Run("内側のOnにだけ未対応の条件があっても拒否する",
			joinOnCase("Joins(q.Node.Parent.On(q.Node.ID.In(1, 2)).On(q.Node.ID.Eq(1))).Find()", predicateHint))
		t.Run("値比較として変換できない条件部品を拒否する",
			joinOnCase("Joins(q.Node.Parent.On(daoexpr.EqAny(q.Node.ID, []int{1}))).Find()", predicateHint))
		t.Run("多段の結合に値の比較を付けた条件を拒否する",
			joinOnCase("Joins("+nested+".On(q.Node.ID.Eq(1))).Find()", "条件付きの関連は Preload を使う"))
		t.Run("親の絞り込みの後に書いた結合条件を拒否する",
			joinOnCase("Where(q.Node.ID.Eq(2)).Joins("+direct+").Find()", positionHint))
		t.Run("最初の呼び出しでも二番目の関連に付けた結合条件を拒否する",
			joinOnCase("Joins(q.Node.Next, "+direct+").Find()", positionHint))
	})
}

func joinOnCase(expr, hint string) func(*testing.T) {
	const source = `package query
import . "go-boilerplate/internal/infrastructure/rdb/driver"
import "gorm.io/gen/field"
import "go-boilerplate/internal/infrastructure/rdb/daoexpr"
var _ = daoexpr.RelationPath
type Node struct {
	ID int "gorm:\"column:id;type:int\""
	ParentID int "gorm:\"column:parent_id;type:int\""
	NextID int "gorm:\"column:next_id;type:int\""
	Parent *Node "gorm:\"->;belongsTo;foreignKey:ParentID;references:ID\""
	Next *Node "gorm:\"->;belongsTo;foreignKey:NextID;references:ID\""
}
const TableNameNode = "nodes"
type node struct { ID, ParentID, NextID field.Int; Parent, Next field.RelationField }
type nodeDo struct{}
func (nodeDo) Create(...*Node) {}
func (node) WithContext(any) nodeDo { return nodeDo{} }
func (nodeDo) Joins(...field.RelationField) nodeDo { return nodeDo{} }
func (nodeDo) Preload(...field.RelationField) nodeDo { return nodeDo{} }
func (nodeDo) Where(...field.Expr) nodeDo { return nodeDo{} }
func (nodeDo) Find() {}
type Query struct { Node node }
func run(q Query) { q.Node.WithContext(WithQueryName(nil,"node")).`
	return func(t *testing.T) {
		t.Parallel()
		u := snippetUnit(t, source+expr+"}")
		cat, err := readCatalog(u.pkg)
		require.NoError(t, err)
		sig, ok := u.pkg.Scope().Lookup("run").Type().(*types.Signature)
		require.True(t, ok)
		c := &checker{
			unit: u, catalog: cat, dao: []string{u.pkg.Path()}, driver: rdbPath + driverDir, expr: rdbPath + exprDir,
			file: u.files[0], queries: map[types.Object]bool{sig.Params().At(0): true},
		}
		body := functionBody(t, c.file, "run")
		stmt, ok := body.List[0].(*ast.ExprStmt)
		require.True(t, ok)
		c.operation(callOf(t, stmt.X))
		if hint == "" {
			assert.Empty(t, c.violations)
			return
		}
		require.Len(t, c.violations, 1)
		assert.Equal(t, ruleJoinOn, c.violations[0].Rule)
		assert.Contains(t, c.violations[0].Message, hint)
	}
}

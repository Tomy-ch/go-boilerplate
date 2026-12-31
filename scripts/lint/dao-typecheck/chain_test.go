package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// start は、WithContext の次のメソッドの呼び出し e の、始まりの表を操作に足します。
func start(t *testing.T, c *checker, e ast.Expr) {
	t.Helper()
	from := selectorOf(t, selectorOf(t, e).X).X
	c.joined(from, c.tableRef(from))
}

func Test_checker_isChain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO のメソッドの呼び出しだけを操作とみなす", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx)", "o.ID.Desc()", "gen.Exists(nil)", "fmt.Sprint()")
			got := verdicts(es, func(e ast.Expr) bool { return c.isChain(callOf(t, e)) })
			assert.Equal(t, []bool{true, false, false, false}, got)
		})
	})
}

func Test_checker_chain(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.chain(callOf(t, e)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わりのメソッドまで続く操作の表を返し、操作として数える", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o."+named+".Limit(1).Find")
			s, ok := es[0].(*ast.SelectorExpr)
			require.True(t, ok)
			got, finished := c.chain(&ast.CallExpr{Fun: s})
			assert.Same(t, c.tableRef(selectorOf(t, selectorOf(t, s.X).X).X), got)
			assert.True(t, finished)
			assert.Equal(t, 1, c.operations)
			assert.Empty(t, c.rules())
		})

		t.Run("途中までの操作は、終わっていないと返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx).Limit(1)")
			_, finished := c.chain(callOf(t, es[0]))
			assert.False(t, finished)
			assert.Zero(t, c.operations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表を作り替えた始まり", ruled(check, `q.Outbox.Table("x").`+named, "position"))
		t.Run("別の DAO の表から始まる操作", ruled(check, `old.Outbox.WithContext(ctx).UpdateSimple(o.Status.Value("x"))`, "position"))
		t.Run("WithContext を通らない始まり", ruled(check, `o.Columns(o.ID)`, "position method"))
		t.Run("許していないメソッド", ruled(check, "o."+named+".Debug()", "method"))

		t.Run("表を決められない操作は、数えない", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "old.Outbox.WithContext(ctx).UpdateSimple()")
			c.chain(callOf(t, es[0]))
			assert.Zero(t, c.operations)
		})

		t.Run("関数の値を呼ぶ形は、操作として扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			got, finished := c.chain(&ast.CallExpr{Fun: ast.NewIdent("f")})
			assert.Nil(t, got)
			assert.False(t, finished)
		})
	})
}

func Test_checker_walkAll(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての式を調べる", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "o.ID", "p.ID")
			c.walkAll(es)
			assert.Equal(t, []string{rulePosition, rulePosition}, c.rules())
		})
	})
}

func associationCase(expr string, valid bool, wantRules ...string) func(*testing.T) {
	const source = `package query
import . "go-boilerplate/internal/infrastructure/rdb/driver"
import "gorm.io/gen/field"
import "go-boilerplate/internal/infrastructure/rdb/daoexpr"
var _ = daoexpr.RelationPath
type Cart struct {
	ID int "gorm:\"column:id;type:int\""
	ParentID int "gorm:\"column:parent_id;type:int\""
	ColumnAtLimit int "gorm:\"column:xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx;type:int\""
	Items []*CartItem "gorm:\"->;foreignKey:CartID\" json:\"items\""
	LatestItem *CartItem "gorm:\"->;foreignKey:CartID\""
	Parent *Cart "gorm:\"->;foreignKey:ParentID;references:ID\""
}
type CartItem struct { Cart *Cart "gorm:\"->;foreignKey:CartID;references:ID\""; ID int "gorm:\"column:id;type:int\""; AddedAt int "gorm:\"column:added_at;type:int\"" }
const TableNameCart = "carts"
const TableNameCartItem = "cart_items"
type cart struct { ID, ParentID, ColumnAtLimit field.Int; Items, LatestItem, Parent field.RelationField }
type cartItem struct { ID, AddedAt field.Int; Cart field.RelationField }
type cartDo struct{}
type cartItemDo struct{}
func (cartDo) Create(...*Cart) {}
func (cartItemDo) Create(...*CartItem) {}
func (cart) WithContext(any) cartDo { return cartDo{} }
func (cartDo) Joins(...field.RelationField) cartDo { return cartDo{} }
func (cartDo) Preload(...field.RelationField) cartDo { return cartDo{} }
func (cartDo) Select(field.Int) cartDo { return cartDo{} }
func (cartDo) Find() {}
func (cartDo) Take() {}
func (cartDo) Delete() {}
func (cartDo) Scan(any) {}
type Query struct { Cart cart; CartItem cartItem }
func (cartItem) WithContext(any) cartDo { return cartDo{} }
func (cartItem) As(string) cartItem { return cartItem{} }
func run(q Query) { q.Cart.WithContext(WithQueryName(nil,"cart")).`
	return func(t *testing.T) {
		t.Parallel()
		code := source
		if colliding, ok := strings.CutPrefix(expr, "item-collision:"); ok {
			const rootColumn = `type CartItem struct { JoinedID int "gorm:\"column:cart__id;type:int\""; `
			code = strings.Replace(code, "type CartItem struct {", rootColumn, 1)
			code = strings.Replace(code, "type cartItem struct {", "type cartItem struct { JoinedID field.Int;", 1)
			expr = "item:" + colliding
		}
		if strings.HasPrefix(expr, "item:") {
			code = strings.Replace(code, "q.Cart.WithContext", "q.CartItem.WithContext", 1)
			expr = strings.TrimPrefix(expr, "item:")
		}
		if aliased, ok := strings.CutPrefix(expr, "item-as-cart:"); ok {
			code = strings.Replace(code, "q.Cart.WithContext", `item := q.CartItem.As("Cart"); item.WithContext`, 1)
			expr = aliased
		}
		u := snippetUnit(t, code+expr+"}")
		cat, err := readCatalog(u.pkg)
		require.NoError(t, err)
		sig, ok := u.pkg.Scope().Lookup("run").Type().(*types.Signature)
		require.True(t, ok)
		q := sig.Params().At(0)
		c := &checker{
			unit: u, catalog: cat, dao: []string{u.pkg.Path()}, driver: rdbPath + driverDir, expr: rdbPath + exprDir,
			file: u.files[0], queries: map[types.Object]bool{q: true}, aliases: map[types.Object]alias{},
		}
		c.walk(functionBody(t, c.file, "run"))
		assert.Equal(t, valid, len(c.violations) == 0, "%v", c.violations)
		if len(wantRules) > 0 {
			assert.Equal(t, wantRules, c.rules())
		}
	}
}

func Test_checker_association(t *testing.T) {
	t.Parallel()

	const preload = "Preload(q.Cart.Items.Order(q.CartItem.AddedAt, q.CartItem.ID))."
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("関連先の絞り込み", associationCase("Preload(q.Cart.Items.On(q.CartItem.ID.IsNull())).Find()", true))
		t.Run("明細付きの一覧", associationCase(preload+"Find()", true))
		t.Run("明細付きの1件", associationCase(preload+"Take()", true))
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("複数行の結合", associationCase("Joins(q.Cart.Items).Find()", false))
		t.Run("全関連の取得", associationCase("Preload(field.Associations).Find()", false))
		t.Run("親の列で並べる", associationCase("Preload(q.Cart.Items.Order(q.CartItem.AddedAt, q.Cart.ID)).Find()", false))
		t.Run("明細数を全親で制限する", associationCase("Preload(q.Cart.Items.Limit(1)).Find()", false))
		t.Run("追加の関連操作", associationCase("Preload(q.Cart.Items.Limit(1).Order(q.CartItem.AddedAt, q.CartItem.ID)).Find()", false))
		t.Run("親の列を絞る", associationCase(preload+"Select(q.Cart.ID).Find()", false))
		t.Run("削除", associationCase(preload+"Delete()", false))
		t.Run("関連を読み込まない Scan", associationCase(preload+"Scan(nil)", false))
	})
}

func Test_checker_followPath(t *testing.T) {
	t.Parallel()

	const preload = "Preload(q.Cart.Items)."
	const nested = "daoexpr.RelationPath(q.CartItem.Cart, q.Cart.Parent)"
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("多段の取得", associationCase("Preload(daoexpr.RelationPath(q.Cart.Items, q.CartItem.Cart)).Find()", true))
		t.Run("列の別名が63バイトに収まる単数の結合", associationCase("item:Joins(q.CartItem.Cart).Find()", true))
		t.Run("結合で別名が長すぎる経路を先読みする", associationCase("item:Preload("+nested+").Find()", true))
		t.Run("親の別名が関連名と重なっても先読みは許可する",
			associationCase("item-as-cart:Preload(q.CartItem.Cart).Find()", true))
		t.Run("関連の列別名に当たる親の列があっても先読みできる",
			associationCase("item-collision:Preload(q.CartItem.Cart).Find()", true))
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("途中に複数行の結合", associationCase("Joins(daoexpr.RelationPath(q.Cart.Items, q.CartItem.Cart)).Find()", false))
		t.Run("多段の結合で列の別名が長すぎる", associationCase("item:Joins("+nested+").Find()", false, ruleAlias))
		t.Run("親の別名が関連の別名と重なる結合を拒否する",
			associationCase("item-as-cart:Joins(q.CartItem.Cart).Find()", false, ruleAlias))
		t.Run("関連の列別名が親の列として照合される結合を拒否する",
			associationCase("item-collision:Joins(q.CartItem.Cart).Find()", false, ruleAlias))
		t.Run("最終表の列が短くても途中の結合で列の別名が長すぎる",
			associationCase("Joins(daoexpr.RelationPath(q.Cart.Parent, q.Cart.LatestItem)).Find()", false, ruleAlias))
		t.Run("接続しない経路", associationCase("Preload(daoexpr.RelationPath(q.Cart.Items, q.Cart.Items)).Find()", false))
		t.Run("重複", associationCase(preload+preload+"Find()", false))
	})
}

func Test_checker_checkJoinAlias(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("多バイト文字の列を含む別名が63バイトに収まる", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			target := &table{columns: map[string]*column{strings.Repeat("列", 18): {}}}
			c.checkJoinAlias(token.NoPos, ".A.Bbbb", target, true)
			assert.Empty(t, c.rules())
		})
		t.Run("先読みの経路では列の別名を検査しない", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			target := &table{columns: map[string]*column{strings.Repeat("列", 19): {}, "external__code": {}}}
			c.checkJoinAlias(token.NoPos, ".A.Bbbb", target, false)
			assert.Empty(t, c.rules())
		})
		t.Run("関連の別名と区切りの異なる親の列は重ならない", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			c.op.tables = []usage{{table: &table{columns: map[string]*column{"primary_owner_id": {}}}}}
			target := &table{columns: map[string]*column{"id": {}}}
			c.checkJoinAlias(token.NoPos, ".PrimaryOwner", target, true)
			assert.Empty(t, c.rules())
		})
		t.Run("関連先が決まらなければ別名の違反は出さない", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			c.checkJoinAlias(token.NoPos, ".A.Bbbb", nil, true)
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("結合先の列名に関連の区切りがあれば違反にする", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			target := &table{columns: map[string]*column{"external__code": {}}}
			c.checkJoinAlias(token.NoPos, ".Owner", target, true)
			require.Len(t, c.violations, 1)
			assert.Equal(t, ruleAlias, c.violations[0].Rule)
			assert.Contains(t, c.violations[0].Message, "external__code")
			assert.Contains(t, c.violations[0].Message, "Preload を使う")
		})
		t.Run("関連の別名と同じ親の列を拒否する", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			c.op.tables = []usage{{table: &table{columns: map[string]*column{"PrimaryOwner__id": {}}}}}
			target := &table{columns: map[string]*column{"id": {}}}
			c.checkJoinAlias(token.NoPos, ".PrimaryOwner", target, true)
			require.Len(t, c.violations, 1)
			assert.Equal(t, ruleAlias, c.violations[0].Rule)
			assert.Contains(t, c.violations[0].Message, "親の列として読まれる")
		})
		t.Run("GORMが親の列へ変換する関連の別名を拒否する", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			c.op.tables = []usage{{table: &table{columns: map[string]*column{"primary_owner__id": {}}}}}
			target := &table{columns: map[string]*column{"id": {}}}
			c.checkJoinAlias(token.NoPos, ".PrimaryOwner", target, true)
			require.Len(t, c.violations, 1)
			assert.Equal(t, ruleAlias, c.violations[0].Rule)
			assert.Contains(t, c.violations[0].Message, "親の列として読まれる")
		})
		t.Run("多バイト文字の列を含む別名が64バイトなら違反にする", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			target := &table{columns: map[string]*column{strings.Repeat("列", 18) + "x": {}}}
			c.checkJoinAlias(token.NoPos, ".A.Bbbb", target, true)
			require.Len(t, c.violations, 1)
			assert.Equal(t, ruleAlias, c.violations[0].Rule)
			assert.Contains(t, c.violations[0].Message, "A__Bbbb")
			assert.Contains(t, c.violations[0].Message, "Preload を使う")
		})
	})
}

func Test_checker_step(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		start(t, c, e)
		assert.True(t, c.step(callOf(t, e), selectorOf(t, e).Sel, outboxOf(t, c)))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("選ぶ列", ruled(check, `o.WithContext(ctx).Select(o.ID)`, ""))
		t.Run("除く列", ruled(check, `o.WithContext(ctx).Omit(o.ID)`, ""))
		t.Run("並び", ruled(check, `o.WithContext(ctx).Order(o.ID)`, ""))
		t.Run("条件", ruled(check, `o.WithContext(ctx).Where(o.ID.Eq(1))`, ""))
		t.Run("否定の条件", ruled(check, `o.WithContext(ctx).Not(o.ID.Eq(1))`, ""))
		t.Run("結び付け", ruled(check, `o.WithContext(ctx).Join(p, p.ID.EqCol(o.MessageID))`, ""))
		t.Run("句", ruled(check, `o.WithContext(ctx).Clauses(clause.Returning{})`, ""))
		t.Run("行の数", ruled(check, `o.WithContext(ctx).Limit(1)`, ""))
		t.Run("飛ばす行の数", ruled(check, `o.WithContext(ctx).Offset(1)`, ""))
		t.Run("返す列", ruled(check, `o.WithContext(ctx).Returning(row, "id")`, ""))
		t.Run("追加", ruled(check, `o.WithContext(ctx).Create(row)`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("選ぶ列に式", ruled(check, `o.WithContext(ctx).Select(o.ID.Desc())`, "position"))
		t.Run("除く列に ALL", ruled(check, `o.WithContext(ctx).Omit(o.ALL)`, "position"))
		t.Run("空の並び", ruled(check, `o.WithContext(ctx).Order()`, ruleEmpty))
		t.Run("空の条件", ruled(check, `o.WithContext(ctx).Where()`, ruleEmpty))
		t.Run("空の否定の条件", ruled(check, `o.WithContext(ctx).Not()`, ruleEmpty))
		t.Run("飛ばす行の数に隠した列", ruled(check, `o.WithContext(ctx).Offset(func() int { _ = o.ID; return 1 }())`, "position"))
		t.Run("並びに ALL", ruled(check, `o.WithContext(ctx).Order(o.ALL)`, "position"))
		t.Run("許していない条件", ruled(check, `o.WithContext(ctx).Where(o.Status.Like("x"))`, "method"))
		t.Run("型の違う結び付け", ruled(check, `o.WithContext(ctx).Join(p, p.ID.EqCol(o.ID))`, "col-type"))
		t.Run("許していない句", ruled(check, `o.WithContext(ctx).Clauses(clause.Limit{})`, "clause"))
		t.Run("行の無い追加", ruled(check, `o.WithContext(ctx).Create()`, "empty"))
	})
}

func Test_checker_offset(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("副問い合わせの Offset", produces(
			`_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Offset(1))).Find()`,
			ruleOffset,
		))
		t.Run("2 回目の Offset", produces("_, "+outbox("Order(q.Outbox.ID).Limit(1).Offset(1).Offset(2).Find()"), ruleOffset))
	})
}

func Test_checker_refuseNamed(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Find で受け取る", produces("_, "+outbox("Select(q.Outbox.ALL).Find()"), ruleScan))
		t.Run("別の名前を付けた列を Find で受け取る", produces("_, "+outbox(`Select(q.Outbox.ID.As("other")).Find()`), ruleScan))
		t.Run("別の名前を付けた列を Take で受け取る", produces("_, "+outbox(`Select(q.Outbox.ID.As("other")).Take()`), ruleScan))
	})
}

func Test_checker_notEmpty(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.notEmpty(callOf(t, e), selectorOf(t, e).Sel) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数がある", ruled(check, `p.Name.In("a")`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が無い", ruled(check, `p.Name.In()`, "empty"))
	})
}

func Test_checker_refuse(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) { c.refuse(e, rulePosition) }

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式の位置に違反を残す", ruled(check, `p.Name`, "position"))
	})
}

func Test_checker_wantColumn(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) { c.wantColumn(e) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名の列", ruled(check, `p.Name`, ""))
		t.Run("表の列", ruled(check, `q.Product.Name`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表", ruled(check, `p`, "position"))
		t.Run("すべての列", ruled(check, `p.ALL`, "position"))
		t.Run("ただの変数", ruled(check, `name`, "position"))
	})
}

func Test_checker_order(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) { c.order(e) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列", ruled(check, `p.Name`, ""))
		t.Run("降順", ruled(check, `p.Name.Desc()`, ""))
		t.Run("昇順", ruled(check, `p.Name.Asc()`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式", ruled(check, `p.Name.Lower()`, "position"))
		t.Run("式の降順", ruled(check, `p.Name.Lower().Desc()`, "position"))
	})
}

func Test_checker_join(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		start(t, c, e)
		c.join(callOf(t, e).Args, true)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の表と条件", ruled(check, `o.WithContext(ctx).Join(p, p.ID.EqCol(o.MessageID))`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表でないものと、型の違う条件", ruled(check, `p.WithContext(ctx).Join(row, p.ID.EqCol(p.Price))`, "position col-type"))
	})
}

func Test_checker_columnCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式のメソッドの呼び出しだけを返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.Name.Lower()", "p.Name", "fmt.Sprint()", `field.NewString("", "")`)
			call, s := c.columnCall(es[0])
			assert.Same(t, es[0], call)
			assert.Equal(t, "Lower", s.Sel.Name)
			for _, e := range es[1:] {
				call, s := c.columnCall(e)
				assert.Nil(t, call)
				assert.Nil(t, s)
			}
		})
	})
}

func Test_checker_condition(t *testing.T) {
	t.Parallel()

	check := func(_ *testing.T, c *checker, e ast.Expr) { c.condition(e) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列どうしの比較", ruled(check, `p.ID.EqCol(p.CategoryID)`, ""))
		t.Run("値との比較", ruled(check, `p.ID.Eq(id)`, ""))
		t.Run("値の並び", ruled(check, `p.Name.In("a", "b")`, ""))
		t.Run("NULL の検査", ruled(check, `p.Name.IsNotNull()`, ""))
		t.Run("EXISTS", ruled(check, `gen.Exists(o.WithContext(ctx))`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("OR", ruled(check, `field.Or(p.ID.Eq(id))`, "position"))
		t.Run("式の比較", ruled(check, `p.LockVersion.Add(1).Eq(1)`, "position"))
		t.Run("許していない比較", ruled(check, `p.CreatedAt.GtCol(p.UpdatedAt)`, "method"))
		t.Run("空の並び", ruled(check, `p.Name.NotIn()`, "empty"))
		t.Run("型の違う値", ruled(check, `t.Uuids.Eq(v)`, "value-type"))
	})
}

func Test_checker_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせをその場に書いた EXISTS を通す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "gen.Exists(o.WithContext(ctx))")
			assert.True(t, c.exists(es[0]))
			assert.Empty(t, c.rules())
		})

		t.Run("ほかの式は、EXISTS でないと返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.ID", "fmt.Sprint(1)", "p.ID.Desc()")
			assert.NotContains(t, verdicts(es, c.exists), true)
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その場に書いていない問い合わせを違反にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "gen.Exists(nil)")
			assert.True(t, c.exists(es[0]))
			assert.Equal(t, []string{rulePosition}, c.rules())
		})
	})
}

func Test_checker_subquery(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読んだ副問い合わせの中身を返し、外側の状態に戻す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.WithContext(ctx).Where(o.ID.IsNull())")
			outer := c.op
			sub := c.subquery(es[0])
			require.NotNil(t, sub)
			assert.Equal(t, []string{"Where"}, sub.steps)
			assert.Same(t, outer, sub.outer)
			assert.Same(t, outer, c.op)
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO の操作でなければ、違反にして nil を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "nil")
			assert.Nil(t, c.subquery(es[0]))
			assert.Equal(t, []string{rulePosition}, c.rules())
		})
	})
}

func Test_checker_compare(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		s := selectorOf(t, e)
		c.compare(callOf(t, e).Args[0], s, c.columnRef(s.X))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB の型が同じ列", ruled(check, `p.CreatedAt.LtCol(p.UpdatedAt)`, ""))
		t.Run("足した値との一致", ruled(check, `p.LockVersion.EqCol(p.LockVersion.Add(1))`, ""))
		t.Run("負の数を足した値より小さい", ruled(check, `p.LockVersion.LtCol(p.LockVersion.Add(-1))`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB の型が違う列", ruled(check, `p.ID.EqCol(p.Price)`, "col-type"))
		t.Run("同じ列", ruled(check, `p.ID.EqCol(p.ID)`, "tautology"))
		t.Run("正の数を足した値より小さい", ruled(check, `p.LockVersion.LtCol(p.LockVersion.Add(1))`, "tautology"))
		t.Run("型を決められない式", ruled(check, `p.ID.EqCol(field.NewField("", "id"))`, "position"))
	})
}

func Test_checker_sameColumn(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		if c.sameColumn(selectorOf(t, e).X, callOf(t, e).Args[0]) {
			c.report(e.Pos(), "same", "")
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の列", ruled(check, `p.ID.EqCol(p.CategoryID)`, ""))
		t.Run("別の別名", ruled(check, `o.ID.EqCol(earlier.ID)`, ""))
		t.Run("別名と、別名の無い表", ruled(check, `p.ID.EqCol(q.Product.ID)`, ""))
		t.Run("列でない式", ruled(check, `p.CreatedAt.LtCol(field.NewTime("", "").Now())`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の入口の変数", ruled(check, `q.Product.ID.EqCol(r.Product.ID)`, "same"))
		t.Run("同じ名前の別名", ruled(check, `p.ID.EqCol(again.ID)`, "same"))
		t.Run("表の名前と同じ別名", ruled(check, `q.Product.ID.EqCol(products.ID)`, "same"))
		t.Run("括弧", ruled(check, `(p).ID.EqCol(p.ID)`, "same"))
	})
}

func Test_checker_expression(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		db, from, ok := c.expression(e)
		if ok {
			c.report(e.Pos(), db, "")
		}
		assert.Equal(t, ok && db != timestamptz, from != nil)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列", ruled(check, `p.Price`, "numeric"))
		t.Run("列への足し算", ruled(check, `p.LockVersion.Add(1)`, "integer"))
		t.Run("DB の時刻", ruled(check, `field.NewTime("", "").Now()`, "timestamp with time zone"))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ただの変数", ruled(check, `name`, "position"))
		t.Run("許していない式", ruled(check, `p.Name.Lower()`, "method"))
		t.Run("時刻への足し算", ruled(check, `p.CreatedAt.Add(time.Second)`, "method"))
		t.Run("列を持たない式", ruled(check, `field.NewString("", "").Lower()`, "position"))
	})
}

func Test_checker_isAddition(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数の列への足し算だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "p.LockVersion.Add(1)", "p.LockVersion.Sub(1)", "p.LockVersion.Mul(1)", "p.CreatedAt.Add(time.Second)")
			got := verdicts(es, func(e ast.Expr) bool {
				s := selectorOf(t, e)
				return c.isAddition(s, c.columnRef(s.X))
			})
			assert.Equal(t, []bool{true, false, false, false}, got)
		})
	})
}

func Test_checker_isBlankTime(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の名前を持たない NewTime だけを認める", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t,
				`field.NewTime("", "")`, `field.NewTime("p", "")`, `field.NewTime("", name)`, `field.NewString("", "")`, "p.CreatedAt",
			)
			got := verdicts(es, c.isBlankTime)
			assert.Equal(t, []bool{true, false, false, false, false}, got)
		})
	})
}

func Test_checker_assignment(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) { t.Helper(); c.assignment(e, outboxOf(t, c)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値", ruled(check, `o.Status.Value("x")`, ""))
		t.Run("足し算", ruled(check, `o.Attempts.Add(1)`, ""))
		t.Run("列", ruled(check, `o.CreatedAt.SetCol(o.NextAttemptAt)`, ""))
		t.Run("NULL を入れられる列の NULL", ruled(check, `o.LastError.Null()`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("代入でない列", ruled(check, `o.Status`, "position"))
		t.Run("列を持たない式", ruled(check, `field.NewString("", "x").Value("x")`, "position"))
		t.Run("別の表の列", ruled(check, `p.Name.Value("x")`, "table"))
		t.Run("型の違う列", ruled(check, `o.CreatedAt.SetCol(o.Status)`, "col-type"))
		t.Run("NULL を入れられない列の NULL", ruled(check, `o.Status.Null()`, "nil"))
		t.Run("ゼロ値", ruled(check, `o.Status.Zero()`, "method"))
		t.Run("日付の列に入れる DB の時刻", ruled(func(t *testing.T, c *checker, e ast.Expr) {
			t.Helper()
			c.assignment(e, c.columnRef(selectorOf(t, e).X).table)
		}, `t.OccurredOn.SetCol(field.NewTime("", "").Now())`, "col-type"))
	})
}

func Test_checker_values(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, c *checker, e ast.Expr) {
		t.Helper()
		c.values(callOf(t, e), c.columnRef(selectorOf(t, e).X))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ型の値", ruled(check, `p.Name.In("a", name)`, ""))
		t.Run("同じ型の並びの展開", ruled(check, `p.Name.In([]string{name}...)`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う型の値", ruled(check, `t.Uuids.Eq(v)`, "value-type"))
		t.Run("違う型の並びの展開", ruled(check, `t.Uuids.In([]driver.Valuer{v}...)`, "value-type"))
		t.Run("並びの中の DAO の値", ruled(check, `p.Name.In([]string{fmt.Sprint(p.ID)}...)`, "position"))
	})
}

func Test_checker_value(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("モデルの型と、NULL を許す列のポインタを外した型を通す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "name", "row.LastError", `"x"`)
			col := outboxOf(t, c).columns["last_error"]
			for _, e := range es {
				c.value(e, col)
			}
			assert.Empty(t, c.rules())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL を許さない列へのポインタ、違う型、型の無い nil、中に現れた DAO の値を違反にする", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "row.LastError", "n", "1", "nil", "fmt.Sprint(o.ID)")
			col := outboxOf(t, c).columns["status"]
			for _, e := range es {
				c.value(e, col)
			}
			assert.Equal(t, []string{ruleValueType, ruleValueType, ruleValueType, ruleNil, rulePosition}, c.rules())
		})
	})
}

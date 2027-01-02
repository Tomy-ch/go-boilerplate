package main

import (
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const miniQuery = `package query
type M struct { ID int "gorm:\"column:id;type:numeric(3,1)\"" }
const TableNameM = "ms"
type product struct { ALL, ID int }
type productDo struct{}
func (productDo) Create(...*M) error { return nil }
type Query struct { db int; Product product }
`

// miniPackage は、miniQuery の old を replacement に替えた、小さな query のパッケージです。
func miniPackage(t *testing.T, old, replacement string) *types.Package {
	t.Helper()
	source := strings.Replace(miniQuery, old, replacement, 1)
	require.True(t, old == "" || source != miniQuery)
	return snippetUnit(t, source).pkg
}

func emptyCatalog() *catalog {
	return &catalog{tables: map[types.Object]*table{}, columns: map[types.Object]*column{}}
}

// refused は、miniQuery の old を replacement に替えた表を、want で断るかを確かめる試験を返します。
func refused(old, replacement string, want error) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		pkg := miniPackage(t, old, replacement)
		require.ErrorIs(t, emptyCatalog().add(pkg, productField(t, pkg)), want)
	}
}

// noModel は、miniQuery の old を replacement に替えると、モデルを読めなくなるかを確かめる試験を返します。
func noModel(old, replacement string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		pkg := miniPackage(t, old, replacement)
		model, _ := modelOf(pkg, productField(t, pkg))
		assert.Nil(t, model)
	}
}

func productField(t *testing.T, pkg *types.Package) *types.Var {
	t.Helper()
	obj, _, _ := types.LookupFieldOrMethod(pkg.Scope().Lookup("Query").Type(), true, pkg, "Product")
	v, ok := obj.(*types.Var)
	require.True(t, ok)
	return v
}

func Test_readCatalog(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("import した query の、すべての表と列を読む", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t)
			cat := importedCatalog(t, c.pkg)
			assert.Len(t, cat.tables, 7)
			o := outboxOf(t, c)
			assert.Len(t, o.columns, 16)
			assert.Equal(t, "jsonb", o.columns["payload"].db)
		})

		t.Run("公開している表だけを読む", func(t *testing.T) {
			t.Parallel()
			cat, err := readCatalog(miniPackage(t, "", ""))
			require.NoError(t, err)
			assert.Len(t, cat.tables, 1)
			assert.Len(t, cat.columns, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Query か表が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := readCatalog(miniPackage(t, "Query struct", "Other struct"))
			require.ErrorIs(t, err, errNoQuery)
			_, err = readCatalog(miniPackage(t, "Product product", ""))
			require.ErrorIs(t, err, errNoQuery)
		})

		t.Run("読めない表が 1 つでもあれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := readCatalog(miniPackage(t, "productDo struct{}", "productDo struct{ M }"))
			require.NoError(t, err)
			_, err = readCatalog(miniPackage(t, ";type:numeric(3,1)", ""))
			require.ErrorIs(t, err, errUntagged)
		})
	})
}

func Test_structOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("構造体の型を返す", func(t *testing.T) {
			t.Parallel()
			pkg := miniPackage(t, "", "")
			assert.Equal(t, 1, structOf(pkg.Scope().Lookup("M")).NumFields())
			assert.Nil(t, structOf(nil))
			assert.Nil(t, structOf(types.Universe.Lookup("int")))
		})
	})
}

func Test_catalog_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の DB の型とモデルの型を覚える", func(t *testing.T) {
			t.Parallel()
			pkg := miniPackage(t, "", "")
			cat := emptyCatalog()
			require.NoError(t, cat.add(pkg, productField(t, pkg)))
			got := cat.tables[productField(t, pkg)]
			assert.Equal(t, "Product", got.name)
			assert.Equal(t, &column{table: got, name: "id", field: "ID", db: "numeric", model: types.Typ[types.Int]}, got.columns["id"])
		})

		t.Run("DB が値を決める列を、書けない列として覚える", func(t *testing.T) {
			t.Parallel()
			pkg := miniPackage(t, "numeric(3,1)", "numeric(3,1);->")
			cat := emptyCatalog()
			require.NoError(t, cat.add(pkg, productField(t, pkg)))
			assert.True(t, cat.tables[productField(t, pkg)].columns["id"].readOnly)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("モデルを求められない", refused("Product product", "Product M", errNoModel))
		t.Run("DAO が構造体でない", refused("product struct { ALL, ID int }", "product int", errNoModel))
		t.Run("モデルに列が無い", refused(`{ ID int "gorm:\"column:id;type:numeric(3,1)\"" }`, "{}", errNoModel))
		t.Run("モデルの列に、列の名前のタグが無い", refused("column:id;", "", errUntagged))
		t.Run("モデルの列が DAO に無い", refused("ALL, ID int", "ALL, Name int", errUnmatched))
		t.Run("DAO の列がモデルに無い", refused("ALL, ID int", "ALL, ID, Extra int", errUnmatched))
		t.Run("同じ列の名前が 2 つある", refused(`\"" }`, `\""; Name int "gorm:\"column:id;type:text\"" }`, errDuplicate))
	})
}

func Test_associationOf(t *testing.T) {
	t.Parallel()

	u := snippetUnit(t, "package model; type Item struct{}; type M struct{ Items []*Item; Item *Item; ID int }")
	row := structOf(u.pkg.Scope().Lookup("M"))
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		many, ok := associationOf(row.Field(0), `json:"-" gorm:"foreignKey:OwnerID;->"`)
		require.True(t, ok)
		assert.True(t, many.many)
		one, ok := associationOf(row.Field(1), `gorm:"->;foreignKey:OwnerID;references:ID"`)
		require.True(t, ok)
		assert.False(t, one.many)
		assert.Same(t, one.row, many.row)

		t.Run("単数の参照に belongsTo が付いていても関連として読む", func(t *testing.T) {
			t.Parallel()
			one, ok := associationOf(row.Field(1), `gorm:"->;belongsTo;foreignKey:OwnerID;references:ID"`)
			require.True(t, ok)
			assert.False(t, one.many)
			assert.Same(t, u.pkg.Scope().Lookup("Item").Type(), one.row)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		_, ok := associationOf(row.Field(2), `gorm:"->;foreignKey:OwnerID"`)
		assert.False(t, ok)
		_, ok = associationOf(row.Field(0), `gorm:"foreignKey:OwnerID"`)
		assert.False(t, ok)
		_, ok = associationOf(row.Field(0), `gorm:"->;foreignKey:OwnerID;<-:create"`)
		assert.False(t, ok)

		t.Run("複数の関連に belongsTo が付いていれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, ok := associationOf(row.Field(0), `gorm:"->;belongsTo;foreignKey:OwnerID"`)
			assert.False(t, ok)
		})

		t.Run("belongsTo に値が付いていれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, ok := associationOf(row.Field(1), `gorm:"->;belongsTo:Item;foreignKey:OwnerID"`)
			assert.False(t, ok)
		})
	})
}

func Test_modelOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Create の引数のモデルを返す", func(t *testing.T) {
			t.Parallel()
			pkg := miniPackage(t, "", "")
			model, table := modelOf(pkg, productField(t, pkg))
			assert.Same(t, pkg.Scope().Lookup("M").Type(), model)
			assert.Equal(t, "ms", table)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DAO の型に名前が無い", noModel("Product product", "Product struct{}"))
		t.Run("Do の型が無い", noModel("Product product", "Product M"))
		t.Run("Create が無い", noModel("productDo) Create", "productDo) Save"))
		t.Run("表の名前の定数が無い", noModel("TableNameM", "OtherName"))
		t.Run("Create に引数が無い", noModel("...*M", ""))
		t.Run("Create の引数が並びでない", noModel("...*M", "M"))
		t.Run("Create の引数が構造体の並びでない", noModel("...*M", "...int"))
	})
}

func Test_gormTag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の名前と DB の型を返す", func(t *testing.T) {
			t.Parallel()
			name, db := gormTag(`json:"id" gorm:"column:id;type:uuid;primaryKey"`)
			assert.Equal(t, "id", name)
			assert.Equal(t, "uuid", db)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gorm のタグが無いか壊れていれば空を返す", func(t *testing.T) {
			t.Parallel()
			name, db := gormTag(`notgorm:"column:id;type:uuid"`)
			assert.Empty(t, name+db)
			name, db = gormTag(`gorm:column`)
			assert.Empty(t, name+db)
		})
	})
}

func Test_dbType(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("括弧の中だけを除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "numeric", dbType("numeric(38,18)"))
			assert.Equal(t, "timestamp with time zone", dbType("timestamp(3) with time zone"))
			assert.Equal(t, "uuid[]", dbType("uuid[]"))
		})
	})
}

func Test_deref(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポインタを 1 段だけ外す", func(t *testing.T) {
			t.Parallel()
			inner := types.NewPointer(types.Typ[types.Int])
			assert.Equal(t, types.Typ[types.Int], deref(inner))
			assert.Equal(t, types.Type(inner), deref(types.NewPointer(inner)))
			assert.Equal(t, types.Typ[types.Int], deref(types.Typ[types.Int]))
		})
	})
}

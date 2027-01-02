package main

import (
	"go/constant"
	"go/types"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	doSuffix   = "Do"
	allColumns = "ALL"
)

var (
	errNoQuery   = xerrors.New("the target package does not import the DAO")
	errNoModel   = xerrors.New("the DAO has no model")
	errUntagged  = xerrors.New("a model field has no column or type tag")
	errUnmatched = xerrors.New("the model fields and the DAO columns differ")
	errDuplicate = xerrors.New("two model fields have the same column")
)

type (
	association struct {
		row  *types.Named
		many bool
	}

	// table は、生成された 1 つの DAO です。db は DB の表の名前で、columns の鍵は DB の列名です。
	table struct {
		name      string
		db        string
		row       *types.Named
		model     *types.Struct
		columns   map[string]*column
		relations map[types.Object]association
	}

	// column は、table の 1 つの列です。name は DB の列名、field はモデルの項目の名前、db は、桁数などを除いた PostgreSQL の型の名前です。
	// hasDefault は、DB に既定値があることを表します。readOnly は、DB が値を決め、書けないことを表します。
	column struct {
		table      *table
		name       string
		field      string
		db         string
		model      types.Type
		hasDefault bool
		readOnly   bool
		isKey      bool
	}

	// catalog は、生成された query のパッケージから読んだ、すべての表と列です。
	catalog struct {
		tables  map[types.Object]*table
		columns map[types.Object]*column
	}
)

func readCatalog(query *types.Package) (*catalog, error) {
	root := structOf(query.Scope().Lookup("Query"))
	if root == nil {
		return nil, errNoQuery
	}
	cat := &catalog{tables: map[types.Object]*table{}, columns: map[types.Object]*column{}}
	for f := range root.Fields() {
		if !f.Exported() {
			continue
		}
		if err := cat.add(query, f); err != nil {
			return nil, err
		}
	}
	if len(cat.tables) == 0 {
		return nil, errNoQuery
	}
	return cat, nil
}

func structOf(obj types.Object) *types.Struct {
	if obj == nil {
		return nil
	}
	s, _ := deref(obj.Type()).Underlying().(*types.Struct)
	return s
}

func (c *catalog) add(query *types.Package, dao *types.Var) error {
	t := &table{name: dao.Name(), columns: map[string]*column{}, relations: map[types.Object]association{}}
	row, db := modelOf(query, dao)
	fields := structOf(dao)
	if row != nil {
		t.row, t.model, t.db = row, structOf(row.Obj()), db
	}
	if t.model == nil || t.model.NumFields() == 0 || fields == nil {
		return xerrors.Wrap(errNoModel, t.name)
	}
	vars := map[string]*types.Var{}
	for f := range fields.Fields() {
		if f.Exported() {
			vars[f.Name()] = f
		}
	}
	delete(vars, allColumns)
	for i := range t.model.NumFields() {
		f := t.model.Field(i)
		if a, ok := associationOf(f, t.model.Tag(i)); ok && vars[f.Name()] != nil {
			t.relations[vars[f.Name()]] = a
			delete(vars, f.Name())
			continue
		}
		name, db := gormTag(t.model.Tag(i))
		if name == "" || db == "" {
			return xerrors.Wrap(errUntagged, t.name+"."+f.Name())
		}
		if t.columns[name] != nil {
			return xerrors.Wrap(errDuplicate, t.name+"."+name)
		}
		v, ok := vars[f.Name()]
		if !ok {
			return xerrors.Wrap(errUnmatched, t.name+"."+f.Name())
		}
		col := &column{table: t, name: name, field: f.Name(), db: db, model: types.Unalias(f.Type())}
		col.readOnly = strings.Contains(t.model.Tag(i), `;->"`)
		col.isKey = isKeyTag(t.model.Tag(i))
		t.columns[name], c.columns[v] = col, col
	}
	if len(vars) != len(t.columns) {
		return xerrors.Wrap(errUnmatched, t.name)
	}
	c.tables[dao] = t
	return nil
}

func associationOf(f *types.Var, tag string) (association, bool) {
	t := f.Type()
	list, many := t.(*types.Slice)
	if many {
		t = list.Elem()
	}
	ptr, ok := t.(*types.Pointer)
	if !ok {
		return association{}, false
	}
	row, ok := ptr.Elem().(*types.Named)
	if !ok {
		return association{}, false
	}
	_, value, _ := strings.Cut(" "+tag, ` gorm:"`)
	value, _, closed := strings.Cut(value, `"`)
	var readOnly, foreign bool
	for setting := range strings.SplitSeq(value, ";") {
		key, v, _ := strings.Cut(setting, ":")
		switch key {
		case "->":
			readOnly = setting == "->"
		case "foreignKey":
			foreign = v != ""
		case "references":
		case "belongsTo":
			if many || setting != "belongsTo" {
				return association{}, false
			}
		default:
			return association{}, false
		}
	}
	return association{row, many}, closed && readOnly && foreign
}

// modelOf は、生成された Create の引数から、dao のモデルと、DB の表の名前を求めます。
func modelOf(query *types.Package, dao *types.Var) (*types.Named, string) {
	named, ok := dao.Type().(*types.Named)
	if !ok {
		return nil, ""
	}
	do := query.Scope().Lookup(named.Obj().Name() + doSuffix)
	if do == nil {
		return nil, ""
	}
	obj, _, _ := types.LookupFieldOrMethod(do.Type(), true, query, "Create")
	fn, ok := obj.(*types.Func)
	if !ok || fn.Signature().Params().Len() != 1 || !fn.Signature().Variadic() {
		return nil, ""
	}
	rows, _ := fn.Signature().Params().At(0).Type().(*types.Slice)
	row, ok := deref(rows.Elem()).(*types.Named)
	if !ok {
		return nil, ""
	}
	name, ok := row.Obj().Pkg().Scope().Lookup("TableName" + row.Obj().Name()).(*types.Const)
	if !ok {
		return nil, ""
	}
	return row, constant.StringVal(name.Val())
}

func gormTag(tag string) (string, string) {
	name, db := "", ""
	_, value, _ := strings.Cut(" "+tag, ` gorm:"`)
	value, _, _ = strings.Cut(value, `"`)
	for setting := range strings.SplitSeq(value, ";") {
		k, v, _ := strings.Cut(setting, ":")
		switch k {
		case "column":
			name = v
		case "type":
			db = dbType(v)
		}
	}
	return name, db
}

// dbType は、numeric(38,18) のような型の名前から、括弧の中を除きます。
func dbType(name string) string {
	head, rest, ok := strings.Cut(name, "(")
	if !ok {
		return name
	}
	_, tail, _ := strings.Cut(rest, ")")
	return head + tail
}

func deref(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		return types.Unalias(p.Elem())
	}
	return types.Unalias(t)
}

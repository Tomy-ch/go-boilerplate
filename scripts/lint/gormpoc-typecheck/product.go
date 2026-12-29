package main

import (
	"go/ast"
	"go/types"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	systemQuery = "/dao/gen/system/query"
	appQuery    = "/dao/gen/app/query"
	driverDir   = "/driver"

	ruleModel = "model"
)

var (
	errNoDAO  = xerrors.New("the package list does not contain the DAO")
	errNoSkip = xerrors.New("a skipped package is not in the list")
	errIdle   = xerrors.New("no DAO operation in the product")
)

// checkProduct は、GORM に依存する自分のモジュールのパッケージを、o.skip とその下を除き、テストを含めて調べます。
func checkProduct(pkgs map[string]listed, o options) (result, error) {
	res := result{Violations: []violation{}}
	if _, ok := pkgs[o.rdb+systemQuery]; !ok {
		return res, errNoDAO
	}
	columns, err := readSchema(o.schema)
	if err != nil {
		return res, err
	}
	targets, err := productPackages(pkgs, o.skip)
	if err != nil {
		return res, err
	}
	books := &ledgers{names: map[string]string{}}
	for _, target := range targets {
		if err := checkTarget(pkgs, target, o.rdb, columns, books, &res); err != nil {
			return res, xerrors.Wrap(err, target)
		}
	}
	if err := books.stray(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(pkgs[o.rdb+systemQuery].Dir))))); err != nil {
		return res, err
	}
	if res.Operations == 0 && !o.allowEmpty {
		return res, errIdle
	}
	res.Passed = len(res.Violations) == 0
	return res, nil
}

// checkTarget は、target のコードと台帳を調べ、結果を res に足します。
func checkTarget(pkgs map[string]listed, target, rdb string, columns schema, books *ledgers, res *result) error {
	units, err := loadUnits(pkgs, target)
	if err != nil {
		return err
	}
	var uses []fixedUse
	var tests []string
	for _, u := range units {
		c, err := checkUnit(u, rdb, []string{rdb + systemQuery, rdb + appQuery}, columns)
		if err != nil {
			return err
		}
		for _, v := range c.violations {
			v.File = path.Join(target, v.File)
			res.Violations = append(res.Violations, v)
		}
		res.Files += len(u.files)
		res.Operations += c.operations
		for i := range c.fixed {
			c.fixed[i].File = path.Join(target, c.fixed[i].File)
		}
		uses, tests = append(uses, c.fixed...), append(tests, u.tests()...)
	}
	unlisted, err := books.match(target, pkgs[target].Dir, uses, tests)
	res.Violations = append(res.Violations, unlisted...)
	return err
}

// productPackages は、skip とその下を除いた、調べるパッケージを返します。
func productPackages(pkgs map[string]listed, skip []string) ([]string, error) {
	under := func(name string) func(string) bool {
		return func(dir string) bool { return name == dir || strings.HasPrefix(name, dir+"/") }
	}
	names := slices.Sorted(maps.Keys(pkgs))
	for _, dir := range skip {
		if !slices.ContainsFunc(names, func(name string) bool { return under(name)(dir) }) {
			return nil, xerrors.Wrap(errNoSkip, dir)
		}
	}
	return slices.DeleteFunc(names, func(name string) bool {
		p := pkgs[name]
		internal, external := testPaths(name)
		deps := slices.Concat(p.Deps, pkgs[internal].Deps, pkgs[external].Deps)
		tested, ok := pkgs[strings.TrimSuffix(name, ".test")]
		return !p.Module.Main || p.ForTest != "" || strings.HasSuffix(name, ".test") && ok && tested.Dir == p.Dir ||
			!slices.Contains(deps, gormPath) || slices.ContainsFunc(skip, under(name))
	}), nil
}

// checkUnit は、u の全ファイルを調べます。部品の関数は、どのファイルから使われてもよいよう、先に全部読みます。
func checkUnit(u *unit, rdb string, dao []string, columns schema) (*checker, error) {
	c := &checker{
		unit: u, catalog: &catalog{tables: map[types.Object]*table{}, columns: map[types.Object]*column{}},
		dao: dao, driver: rdb + driverDir, expr: rdb + exprDir, product: true, search: true,
		queries: map[types.Object]bool{}, aliases: map[types.Object]alias{}, parts: map[types.Object]*part{},
		results: map[types.Object]bool{},
	}
	for _, p := range u.pkg.Imports() {
		if !slices.Contains(c.dao, p.Path()) {
			continue
		}
		cat, err := readCatalog(p)
		if err != nil {
			return nil, err
		}
		maps.Copy(c.tables, cat.tables)
		maps.Copy(c.columns, cat.columns)
	}
	if err := columns.apply(c.catalog); err != nil {
		return nil, err
	}
	for _, f := range u.files {
		c.guarded = append(c.guarded, c.guards(f)...)
		c.readParts(f)
	}
	for _, f := range u.files {
		c.search, c.file = c.searches(f), f
		if !slices.ContainsFunc(dao, func(path string) bool { return !usesQuery(u, f, path) }) {
			c.report(f.Name.Pos(), rulePosition, "1 つのファイルで、2 つの DAO を使っている")
		}
		c.models(f)
		c.walk(f)
	}
	return c, nil
}

func (c *checker) searches(f *ast.File) bool {
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || found {
			return !found
		}
		fn, isFunc := c.info.Uses[id].(*types.Func)
		found = c.parts[c.info.Uses[id]] != nil || c.parts[c.info.Defs[id]] != nil ||
			isFunc && fn.Name() == countMethod && isIn(fn, append(c.dao, genPath)...)
		return !found
	})
	return found
}

// models は、手で書いた表のモデル（TableName を持つ型）と、gorm パッケージの DB 以外の型と関数の使用を違反にします。
func (c *checker) models(f *ast.File) {
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
<<<<<<< HEAD
			if c.clausePartOf(n) != nil {
				return false
			}
=======
>>>>>>> feature/1836-dao-join-lateral
			if fn, ok := c.info.Defs[n.Name].(*types.Func); ok && n.Name.Name == "TableName" && namesTable(fn.Signature()) {
				c.report(n.Pos(), ruleModel, "表の名前を持つ型を、手で書いている")
			}
			return c.clauseTexts(n) == nil
		case *ast.Ident:
			obj := c.info.Uses[n]
			fn, isFunc := obj.(*types.Func)
			_, isType := obj.(*types.TypeName)
			if (isType && n.Name != "DB" || isFunc && fn.Signature().Recv() == nil) && obj.Pkg() != nil && obj.Pkg().Path() == gormPath {
				c.report(n.Pos(), ruleModel, "GORM の型か関数を使っている: "+n.Name)
			}
		}
		return true
	})
}

// namesTable は、sig が、GORM が表の名前を読むメソッドの形なら真を返します。
func namesTable(sig *types.Signature) bool {
	return sig.Recv() != nil && sig.Results().Len() == 1 && types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) &&
		(sig.Params().Len() == 0 || sig.Params().Len() == 1 && isNamed(sig.Params().At(0).Type(), gormPath+"/schema", "Namer"))
}

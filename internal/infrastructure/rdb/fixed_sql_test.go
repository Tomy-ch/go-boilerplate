package rdb_test

import (
	"context"
	"go/ast"      //nolint:depguard // テスト専用。非公開の SQL の定数と、受ける構造体の列を読むのに必須（製品のコードは go/ を使わない）。
	"go/constant" //nolint:depguard // テスト専用。非公開の SQL の定数と、受ける構造体の列を読むのに必須（製品のコードは go/ を使わない）。
	"go/parser"   //nolint:depguard // テスト専用。非公開の SQL の定数と、受ける構造体の列を読むのに必須（製品のコードは go/ を使わない）。
	"go/token"    //nolint:depguard // テスト専用。非公開の SQL の定数と、受ける構造体の列を読むのに必須（製品のコードは go/ を使わない）。
	"go/types"    //nolint:depguard // テスト専用。非公開の SQL の定数と、受ける構造体の列を読むのに必須（製品のコードは go/ を使わない）。
	"io/fs"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	modulePrefix = "go-boilerplate/"
	rdbRoot      = "internal/infrastructure/rdb"
	ledgerFile   = "fixed_sql.yaml"
)

// unpreparable は、PREPARE が受け付けない SET LOCAL の文です。文に表も列も無いので、確かめる対象も無い。
var unpreparable = []string{"ResetClaimLockTimeout", "SetClaimLockTimeout"}

type (
	fixedSQL struct {
		name string
		at   string
		text string
		want received
	}

	// received は、single が真なら列を 1 つ要求し、列名は問いません。
	received struct {
		single  bool
		columns []string
	}

	ledgerRow struct {
		Name     string `yaml:"name"`
		SQL      string `yaml:"sql"`
		Function string `yaml:"function"`
	}

	source struct {
		pkg   *types.Package
		info  *types.Info
		files []*ast.File
	}

	sources struct {
		root   string
		fset   *token.FileSet
		loaded map[string]*types.Package
	}
)

func loadFixedSQL(t *testing.T, root string) ([]fixedSQL, []string) {
	t.Helper()

	var statements []fixedSQL
	var problems []string
	for _, file := range ledgerFiles(t, root) {
		dir, err := filepath.Rel(root, filepath.Dir(file))
		require.NoError(t, err)
		dir = filepath.ToSlash(dir)

		body, err := pkgfs.OS{}.ReadFile(file)
		require.NoError(t, err)
		var rows []ledgerRow
		require.NoError(t, yaml.Unmarshal(body, &rows), file)
		if len(rows) == 0 {
			problems = append(problems, dir+": 台帳に行が無い")
			continue
		}

		src, err := newSources(root).read(dir, false)
		require.NoError(t, err)
		for _, row := range rows {
			statement, problem := src.statement(row)
			statement.at = dir
			if problem != "" {
				problems = append(problems, dir+": "+row.Name+": "+problem)
				continue
			}
			statements = append(statements, statement)
		}
	}
	if len(statements) == 0 {
		problems = append(problems, "固定の SQL を 1 件も読めなかった")
	}
	return statements, problems
}

func ledgerFiles(t *testing.T, root string) []string {
	t.Helper()

	var files []string
	err := filepath.WalkDir(filepath.Join(root, rdbRoot), func(file string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && (d.Name() == "gormpoc" || d.Name() == "txpoc"):
			return filepath.SkipDir
		case d.Name() == ledgerFile:
			files = append(files, file)
		}
		return nil
	})
	require.NoError(t, err)
	return files
}

func newSources(root string) *sources {
	return &sources{root: root, fset: token.NewFileSet(), loaded: map[string]*types.Package{}}
}

// Import は、types.Importer の実装です。
func (s *sources) Import(importPath string) (*types.Package, error) {
	if pkg, ok := s.loaded[importPath]; ok {
		return pkg, nil
	}
	dir := strings.TrimPrefix(importPath, modulePrefix)
	if strings.HasPrefix(dir, rdbRoot+"/") {
		src, err := s.read(dir, true)
		if err != nil {
			return nil, err
		}
		s.loaded[importPath] = src.pkg
		return src.pkg, nil
	}
	name := path.Base(importPath)
	if _, err := strconv.Atoi(strings.TrimPrefix(name, "v")); err == nil {
		name = path.Base(path.Dir(importPath))
	}
	pkg := types.NewPackage(importPath, name)
	pkg.MarkComplete()
	s.loaded[importPath] = pkg
	return pkg, nil
}

func (s *sources) read(dir string, declarationsOnly bool) (*source, error) {
	names, err := filepath.Glob(filepath.Join(s.root, filepath.FromSlash(dir), "*.go"))
	if err != nil {
		return nil, err
	}
	src := &source{info: &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(s.fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		src.files = append(src.files, file)
	}
	// 空のパッケージで代えた import の名前は必ず解決に失敗するため、型の誤りは集めない。
	conf := types.Config{Importer: s, IgnoreFuncBodies: declarationsOnly, Error: func(error) {}}
	src.pkg, _ = conf.Check(modulePrefix+dir, s.fset, src.files, src.info)
	return src, nil
}

func (s *source) statement(row ledgerRow) (fixedSQL, string) {
	text, ok := s.pkg.Scope().Lookup(row.SQL).(*types.Const)
	if !ok || text.Val().Kind() != constant.String {
		return fixedSQL{}, "文字列の定数 " + row.SQL + " を読めない"
	}
	calls := s.calls(row)
	if len(calls) != 1 {
		return fixedSQL{}, row.Function + " の中で " + row.SQL + " を送る所が、1 つではなく " + strconv.Itoa(len(calls)) + " つある"
	}
	want, problem := s.received(calls[0])
	return fixedSQL{name: row.Name, text: constant.StringVal(text.Val()), want: want}, problem
}

func (s *source) calls(row ledgerRow) []*ast.CallExpr {
	var calls []*ast.CallExpr
	for _, file := range s.files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || functionName(fn) != row.Function {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok && sends(call, row.SQL) {
					calls = append(calls, call)
				}
				return true
			})
		}
	}
	return calls
}

func functionName(fn *ast.FuncDecl) string {
	if fn.Recv == nil {
		return fn.Name.Name
	}
	receiver := fn.Recv.List[0].Type
	if star, ok := receiver.(*ast.StarExpr); ok {
		receiver = star.X
	}
	if name, ok := receiver.(*ast.Ident); ok {
		return name.Name + "." + fn.Name.Name
	}
	return ""
}

func sends(call *ast.CallExpr, sql string) bool {
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch method.Sel.Name {
	case "Exec":
		return passes(call, sql)
	case "Scan", "Take":
		raw, ok := method.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		inner, ok := raw.Fun.(*ast.SelectorExpr)
		return ok && inner.Sel.Name == "Raw" && passes(raw, sql)
	}
	return false
}

func passes(call *ast.CallExpr, sql string) bool {
	if len(call.Args) == 0 {
		return false
	}
	name, ok := call.Args[0].(*ast.Ident)
	return ok && name.Name == sql
}

func (s *source) received(call *ast.CallExpr) (received, string) {
	if method, ok := call.Fun.(*ast.SelectorExpr); ok && method.Sel.Name == "Exec" {
		return received{}, ""
	}
	to := s.info.TypeOf(call.Args[0])
	for {
		switch t := to.(type) {
		case *types.Pointer:
			to = t.Elem()
			continue
		case *types.Slice:
			to = t.Elem()
			continue
		}
		break
	}
	// 空のパッケージで代えた外の型（uuid.UUID など）は nil か invalid になる。中身が分からないので、1 つの値としてだけ許す。
	if to == nil {
		return received{single: true}, ""
	}
	switch t := to.Underlying().(type) {
	case *types.Basic:
		return received{single: true}, ""
	case *types.Struct:
		columns, problem := structColumns(t)
		return received{columns: columns}, problem
	}
	return received{}, "受ける型が、構造体でも 1 つの値でもない: " + to.String()
}

func structColumns(s *types.Struct) ([]string, string) {
	var columns []string
	for i := range s.NumFields() {
		field := s.Field(i)
		if inner, ok := field.Type().Underlying().(*types.Struct); ok && field.Embedded() {
			embedded, problem := structColumns(inner)
			if problem != "" {
				return nil, problem
			}
			columns = append(columns, embedded...)
			continue
		}
		column := columnTag(s.Tag(i))
		if column == "" {
			return nil, "受ける構造体の " + field.Name() + " に、gorm の column のタグが無い"
		}
		columns = append(columns, column)
	}
	return columns, ""
}

func columnTag(tag string) string {
	_, rest, _ := strings.Cut(tag, `gorm:"`)
	options, _, _ := strings.Cut(rest, `"`)
	for option := range strings.SplitSeq(options, ";") {
		if column, ok := strings.CutPrefix(option, "column:"); ok {
			return column
		}
	}
	return ""
}

func preparable(statements []fixedSQL) ([]fixedSQL, []string) {
	var rest []fixedSQL
	var excluded, problems []string
	for _, s := range statements {
		if !slices.Contains(unpreparable, s.name) {
			rest = append(rest, s)
			continue
		}
		excluded = append(excluded, s.name)
		if !strings.HasPrefix(s.text, "SET LOCAL ") {
			problems = append(problems, s.at+": "+s.name+": 除外した文が、SET LOCAL ではない")
		}
	}
	slices.Sort(excluded)
	if !slices.Equal(excluded, unpreparable) {
		problems = append(problems, "除外する文が、台帳と合わない: "+strings.Join(excluded, ", "))
	}
	return rest, problems
}

func fixedSQLProblems(ctx context.Context, db driver.DatabaseDriver, statements []fixedSQL) []string {
	var problems []string
	for _, s := range statements {
		columns, err := preparedColumns(ctx, db, s.text)
		if err != nil {
			problems = append(problems, s.at+": "+s.name+": "+err.Error())
			continue
		}
		if problem := s.want.mismatch(columns); problem != "" {
			problems = append(problems, s.at+": "+s.name+": "+problem)
		}
	}
	return problems
}

// preparedColumns は、sql を実行せずに PREPARE し、返す列の名前を返します。
func preparedColumns(ctx context.Context, db driver.DatabaseDriver, sql string) ([]string, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	prepared, err := tx.Prepare(ctx, "", sql)
	if err != nil {
		return nil, err
	}
	columns := make([]string, 0, len(prepared.Fields))
	for _, field := range prepared.Fields {
		columns = append(columns, field.Name)
	}
	return columns, nil
}

func (r received) mismatch(columns []string) string {
	if r.single {
		if len(columns) != 1 {
			return "1 つの値で受けるのに、返す列が 1 つではない: " + strings.Join(columns, ", ")
		}
		return ""
	}
	got, want := slices.Sorted(slices.Values(columns)), slices.Sorted(slices.Values(r.columns))
	if !slices.Equal(got, want) {
		return "返す列 [" + strings.Join(got, ", ") + "] と、受ける列 [" + strings.Join(want, ", ") + "] が違う"
	}
	if len(slices.Compact(got)) != len(columns) {
		return "同じ名前の列がある: " + strings.Join(columns, ", ")
	}
	return ""
}

func TestFixedSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳のすべての文が、いまのスキーマで PREPARE でき、返す列が受ける側と一致する", func(t *testing.T) {
			t.Parallel()

			_, file, _, ok := runtime.Caller(0)
			require.True(t, ok)
			statements, unread := loadFixedSQL(t, filepath.Join(filepath.Dir(file), "..", "..", ".."))
			require.Empty(t, unread)
			statements, misplaced := preparable(statements)
			require.Empty(t, misplaced)

			db := testkit.NewTestDB(t)
			// PREPARE は表のロックを待つので、ほかのパッケージの CASCADE TRUNCATE と重ならないようにする。
			testkit.HoldSuiteSerialization(t, db)

			assert.Empty(t, fixedSQLProblems(t.Context(), db, statements))
		})
	})
}

func Test_fixedSQLProblems(t *testing.T) {
	t.Parallel()

	db := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, db)
	problems := func(t *testing.T, text string, want received) []string {
		t.Helper()

		return fixedSQLProblems(t.Context(), db, []fixedSQL{{name: "sample", at: "dir", text: text, want: want}})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の並びが違っても、名前がそろえば何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, problems(t, "SELECT id, status FROM outbox WHERE message_id = $1", received{columns: []string{"status", "id"}}))
		})

		t.Run("RETURNING の無い更新は、列を受けなければ何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, problems(t, "DELETE FROM outbox WHERE message_id = $1", received{}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い表を、文の場所と名前を付けて返す", func(t *testing.T) {
			t.Parallel()

			got := problems(t, "SELECT id FROM no_such_table", received{single: true})
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "dir: sample: ")
			assert.Contains(t, got[0], "42P01")
		})

		t.Run("無い列を返す", func(t *testing.T) {
			t.Parallel()

			got := problems(t, "SELECT no_such_column FROM outbox", received{single: true})
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "42703")
		})

		t.Run("比べられない型を返す", func(t *testing.T) {
			t.Parallel()

			got := problems(t, "SELECT id FROM outbox WHERE created_at = 1", received{single: true})
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "42883")
		})

		t.Run("構造体に無い列を返す文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dir: sample: 返す列 [id, status] と、受ける列 [id] が違う"},
				problems(t, "SELECT id, status FROM outbox", received{columns: []string{"id"}}))
		})

		t.Run("構造体の列を返さない文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dir: sample: 返す列 [id] と、受ける列 [id, status] が違う"},
				problems(t, "SELECT id FROM outbox", received{columns: []string{"id", "status"}}))
		})

		t.Run("1 つの値で受けるのに 2 列を返す文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dir: sample: 1 つの値で受けるのに、返す列が 1 つではない: id, status"},
				problems(t, "SELECT id, status FROM outbox", received{single: true}))
		})

		t.Run("列を受けないのに RETURNING がある文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dir: sample: 返す列 [id] と、受ける列 [] が違う"},
				problems(t, "DELETE FROM outbox WHERE message_id = $1 RETURNING id", received{}))
		})

		t.Run("受ける側と同じでも、同じ名前の列が 2 つある文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dir: sample: 同じ名前の列がある: id, id"},
				problems(t, "SELECT id, id FROM outbox", received{columns: []string{"id", "id"}}))
		})
	})
}

func Test_preparable(t *testing.T) {
	t.Parallel()

	set := fixedSQL{name: "SetClaimLockTimeout", at: "dir", text: "SET LOCAL lock_timeout = '3s'"}
	reset := fixedSQL{name: "ResetClaimLockTimeout", at: "dir", text: "SET LOCAL lock_timeout TO DEFAULT"}
	find := fixedSQL{name: "sample.find", at: "dir", text: "SELECT 1"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外する 2 件だけを除く", func(t *testing.T) {
			t.Parallel()

			rest, problems := preparable([]fixedSQL{set, find, reset})
			assert.Equal(t, []fixedSQL{find}, rest)
			assert.Empty(t, problems)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外する文が台帳に無ければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := preparable([]fixedSQL{set, find})
			assert.Equal(t, []string{"除外する文が、台帳と合わない: SetClaimLockTimeout"}, problems)
		})

		t.Run("除外する文が SET LOCAL でなければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			changed := set
			changed.text = "UPDATE outbox SET status = 'dead'"
			_, problems := preparable([]fixedSQL{changed, reset})
			assert.Equal(t, []string{"dir: SetClaimLockTimeout: 除外した文が、SET LOCAL ではない"}, problems)
		})
	})
}

func writeSample(t *testing.T, ledger, code string) string {
	t.Helper()

	root := t.TempDir()
	dir := filepath.Join(root, rdbRoot, "sample")
	require.NoError(t, pkgfs.OS{}.MkdirAll(dir, 0o750))
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, ledgerFile), []byte(ledger), 0o600))
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, "sample.go"), []byte(code), 0o600))
	return root
}

func Test_loadFixedSQL(t *testing.T) {
	t.Parallel()

	const ledger = "- name: sample.find\n  sql: findSQL\n  function: store.Find\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("連結した定数と、埋め込みを含む構造体の列を読む", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

import "example.com/other/uuid"

type store struct{}

type base struct {
	ID uuid.UUID `+"`gorm:\"column:id;primaryKey\"`"+`
}

type row struct {
	base

	Total int64 `+"`json:\"t\" gorm:\"column:total\"`"+`
}

const table = "samples"

const findSQL = "SELECT id, total FROM " + table

func (s *store) Find() error {
	var rows []*row
	return driver.Gorm(nil, nil).Raw(findSQL).Scan(&rows).Error
}
`))

			assert.Empty(t, problems)
			assert.Equal(t, []fixedSQL{{
				name: "sample.find",
				at:   rdbRoot + "/sample",
				text: "SELECT id, total FROM samples",
				want: received{columns: []string{"id", "total"}},
			}}, statements)
		})

		t.Run("中身の分からない外の型は、1 つの値として読む", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

import "example.com/other/uuid"

type store struct{}

const findSQL = "SELECT id FROM samples"

func (s store) Find() error {
	var ids []uuid.UUID
	return driver.Gorm(nil, nil).Raw(findSQL).Scan(&ids).Error
}
`))

			assert.Empty(t, problems)
			require.Len(t, statements, 1)
			assert.Equal(t, received{single: true}, statements[0].want)
		})

		t.Run("Exec で送る文は、列を受けない", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

const findSQL = "DELETE FROM samples"

func (s store) Find() error { return driver.Gorm(nil, nil).Exec(findSQL).Error }
`))

			assert.Empty(t, problems)
			require.Len(t, statements, 1)
			assert.Equal(t, received{}, statements[0].want)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳に行が無ければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, "[]\n", "package sample\n"))

			assert.Empty(t, statements)
			assert.Equal(t, []string{rdbRoot + "/sample: 台帳に行が無い", "固定の SQL を 1 件も読めなかった"}, problems)
		})

		t.Run("台帳が 1 つも無ければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, pkgfs.OS{}.MkdirAll(filepath.Join(root, rdbRoot), 0o750))

			statements, problems := loadFixedSQL(t, root)

			assert.Empty(t, statements)
			assert.Equal(t, []string{"固定の SQL を 1 件も読めなかった"}, problems)
		})

		t.Run("定数が無ければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

func (s store) Find() error { return driver.Gorm(nil, nil).Exec(findSQL).Error }
`))

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: 文字列の定数 findSQL を読めない")
		})

		t.Run("台帳の関数が定数を送っていなければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

const findSQL = "DELETE FROM samples"

func (s store) Other() error { return driver.Gorm(nil, nil).Exec(findSQL).Error }
`))

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: store.Find の中で findSQL を送る所が、1 つではなく 0 つある")
		})

		t.Run("受ける構造体に column のタグが無ければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

const findSQL = "SELECT total FROM samples"

func (s store) Find() error {
	var row struct{ Total int64 }
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&row).Error
}
`))

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: 受ける構造体の Total に、gorm の column のタグが無い")
		})

		t.Run("受ける型が構造体でも 1 つの値でもなければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

const findSQL = "SELECT total FROM samples"

func (s store) Find() error {
	var row map[string]any
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&row).Error
}
`))

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: 受ける型が、構造体でも 1 つの値でもない: map[string]any")
		})
	})
}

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
		failed []string
	}
)

func loadFixedSQL(t *testing.T, root string) ([]fixedSQL, []string) {
	t.Helper()

	var statements []fixedSQL
	var problems []string
	packages := newSources(root)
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

		src, err := packages.read(dir, false)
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
	problems = append(problems, packages.failed...)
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
	if dir, ok := strings.CutPrefix(importPath, modulePrefix); ok {
		// 読み終わるまで空のパッケージを置く。ビルドから外れたファイルの import で循環しても、再帰が止まる。
		s.loaded[importPath] = types.NewPackage(importPath, path.Base(importPath))
		src, err := s.read(dir, true)
		if err != nil {
			s.failed = append(s.failed, dir+": 読めない: "+err.Error())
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
	calls := s.calls(row.Function, text)
	if len(calls) != 1 {
		return fixedSQL{}, row.Function + " の中で " + row.SQL + " を送る所が、1 つではなく " + strconv.Itoa(len(calls)) + " つある"
	}
	want, problem := s.received(calls[0])
	return fixedSQL{name: row.Name, text: constant.StringVal(text.Val()), want: want}, problem
}

func (s *source) calls(function string, sql types.Object) []*ast.CallExpr {
	var calls []*ast.CallExpr
	for _, file := range s.files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || functionName(fn) != function {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok && s.sends(call, sql) {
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

func (s *source) sends(call *ast.CallExpr, sql types.Object) bool {
	receiver, method := methodCall(call)
	switch method {
	case "Exec":
		return s.passes(call, receiver, sql)
	case "Scan", "Take":
		raw, ok := receiver.(*ast.CallExpr)
		if !ok {
			return false
		}
		root, method := methodCall(raw)
		return method == "Raw" && s.passes(raw, root, sql)
	}
	return false
}

func methodCall(call *ast.CallExpr) (ast.Expr, string) {
	method, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return nil, ""
	}
	return ast.Unparen(method.X), method.Sel.Name
}

// passes は、root が driver.Gorm(...) で、call が最初の引数に sql の定数を渡していれば真を返します。
func (s *source) passes(call *ast.CallExpr, root ast.Expr, sql types.Object) bool {
	gorm, ok := root.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	from, ok := ast.Unparen(gorm.Fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := s.info.Uses[from.Sel].(*types.Func)
	if !ok || fn.FullName() != modulePrefix+rdbRoot+"/driver.Gorm" {
		return false
	}
	name, ok := ast.Unparen(call.Args[0]).(*ast.Ident)
	return ok && s.info.Uses[name] == sql
}

func (s *source) received(call *ast.CallExpr) (received, string) {
	if _, method := methodCall(call); method == "Exec" {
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
	// 空のパッケージで代えた外部のモジュールの型（time.Time など）は nil か invalid になる。中身が分からないので、1 つの値としてだけ許す。
	if to == nil {
		return received{single: true}, ""
	}
	switch t := to.Underlying().(type) {
	case *types.Basic:
		return received{single: true}, ""
	case *types.Struct:
		columns, problem := structColumns(t)
		if problem == "" && len(columns) == 0 && types.NewMethodSet(types.NewPointer(to)).Lookup(nil, "Scan") != nil {
			return received{single: true}, ""
		}
		return received{columns: columns}, problem
	}
	return received{}, "受ける型が、構造体でも 1 つの値でもない: " + to.String()
}

func structColumns(s *types.Struct) ([]string, string) {
	var columns []string
	for i := range s.NumFields() {
		field := s.Field(i)
		if !field.Exported() {
			continue
		}
		if inner, ok := field.Type().Underlying().(*types.Struct); ok && field.Embedded() {
			if s.Tag(i) != "" {
				return nil, "受ける構造体の埋め込み " + field.Name() + " に、タグがある"
			}
			embedded, problem := structColumns(inner)
			if problem != "" {
				return nil, problem
			}
			columns = append(columns, embedded...)
			continue
		}
		column := readableColumn(s.Tag(i))
		if column == "" {
			return nil, "受ける構造体の " + field.Name() + " に、gorm の column のタグが無いか、読み込みを止めるタグがある"
		}
		columns = append(columns, column)
	}
	return columns, ""
}

func readableColumn(tag string) string {
	_, rest, _ := strings.Cut(tag, `gorm:"`)
	options, _, _ := strings.Cut(rest, `"`)
	column := ""
	for option := range strings.SplitSeq(options, ";") {
		// 「-」で始まる指定のうち、読み込みを必ず残すのは「->」だけ。
		if option = strings.TrimSpace(option); strings.HasPrefix(option, "-") && option != "->" {
			return ""
		}
		if name, ok := strings.CutPrefix(option, "column:"); ok {
			column = name
		}
	}
	return column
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

		t.Run("実行すると失敗する文でも、PREPARE できれば何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, problems(t, "SELECT 1 / 0 AS id", received{single: true}))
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

		t.Run("1 つの値で受けるのに列を返さない文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"dir: sample: 1 つの値で受けるのに、返す列が 1 つではない: "},
				problems(t, "DELETE FROM outbox WHERE message_id = $1", received{single: true}))
		})

		t.Run("正しい文の後に続く違反も、全部返す", func(t *testing.T) {
			t.Parallel()

			got := fixedSQLProblems(t.Context(), db, []fixedSQL{
				{name: "ok", at: "dir", text: "SELECT id FROM outbox", want: received{single: true}},
				{name: "broken", at: "dir", text: "SELECT id FROM no_such_table", want: received{single: true}},
				{name: "extra", at: "dir", text: "SELECT id, status FROM outbox", want: received{columns: []string{"id"}}},
			})
			require.Len(t, got, 2)
			assert.Contains(t, got[0], "dir: broken: ")
			assert.Contains(t, got[0], "42P01")
			assert.Equal(t, "dir: extra: 返す列 [id, status] と、受ける列 [id] が違う", got[1])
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

			rest, problems := preparable([]fixedSQL{set, find})
			assert.Equal(t, []fixedSQL{find}, rest)
			assert.Equal(t, []string{"除外する文が、台帳と合わない: SetClaimLockTimeout"}, problems)
		})

		t.Run("除外する名前が重なれば、理由を返す", func(t *testing.T) {
			t.Parallel()

			rest, problems := preparable([]fixedSQL{set, set, find, reset})
			assert.Equal(t, []fixedSQL{find}, rest)
			assert.Equal(t, []string{"除外する文が、台帳と合わない: ResetClaimLockTimeout, SetClaimLockTimeout, SetClaimLockTimeout"}, problems)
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
	writeSource(t, root, rdbRoot+"/driver/gorm.go", "package driver\n\nfunc Gorm(ctx, db any) *gorm.DB { return nil }\n")
	writeSource(t, root, rdbRoot+"/sample/"+ledgerFile, ledger)
	writeSource(t, root, rdbRoot+"/sample/sample.go",
		strings.Replace(code, "package sample\n", "package sample\n\nimport \"go-boilerplate/internal/infrastructure/rdb/driver\"\n", 1))
	return root
}

func writeSource(t *testing.T, root, name, body string) {
	t.Helper()

	file := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, pkgfs.OS{}.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, pkgfs.OS{}.WriteFile(file, []byte(body), 0o600))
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

type Base struct {
	ID uuid.UUID `+"`gorm:\"column:id;primaryKey\"`"+`
}

type row struct {
	Base

	Total int64 `+"`json:\"t\" gorm:\"column:total;->\"`"+`

	hidden string `+"`gorm:\"column:hidden\"`"+`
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

		t.Run("Scan を持つ型は、構造体でも 1 つの値として読む", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

type code struct{ value string }

func (c *code) Scan(src any) error { return nil }

const findSQL = "SELECT code FROM samples"

func (s store) Find() error {
	var codes []code
	return driver.Gorm(nil, nil).Raw(findSQL).Scan(&codes).Error
}
`))

			assert.Empty(t, problems)
			require.Len(t, statements, 1)
			assert.Equal(t, received{single: true}, statements[0].want)
		})

		t.Run("Scan を持っていても、column のタグがあれば列を読む", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

type row struct {
	ID     int64  `+"`gorm:\"column:id\"`"+`
	Status string `+"`gorm:\"column:status\"`"+`
}

func (r *row) Scan(src any) error { return nil }

const findSQL = "SELECT id FROM samples"

func (s store) Find() error {
	var r row
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&r).Error
}
`))

			assert.Empty(t, problems)
			require.Len(t, statements, 1)
			assert.Equal(t, received{columns: []string{"id", "status"}}, statements[0].want)
		})

		t.Run("台帳の複数の行を、書いた順に全部読む", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(
				t,
				writeSample(t, ledger+"- name: sample.delete\n  sql: deleteSQL\n  function: Delete\n", `package sample

type store struct{}

const (
	findSQL   = "SELECT total FROM samples"
	deleteSQL = "DELETE FROM samples"
)

func (s store) Find() error {
	var total int64
	return driver.Gorm(nil, nil).Raw((findSQL)).Take(&total).Error
}

func Delete() error { return driver.Gorm(nil, nil).Exec(deleteSQL).Error }
`),
			)

			assert.Empty(t, problems)
			assert.Equal(t, []fixedSQL{
				{name: "sample.find", at: rdbRoot + "/sample", text: "SELECT total FROM samples", want: received{single: true}},
				{name: "sample.delete", at: rdbRoot + "/sample", text: "DELETE FROM samples"},
			}, statements)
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

		t.Run("同じ定数を 2 か所で送る行だけを外し、理由を返す", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(
				t,
				writeSample(t, ledger+"- name: sample.delete\n  sql: deleteSQL\n  function: Delete\n", `package sample

type store struct{}

const (
	findSQL   = "DELETE FROM samples"
	deleteSQL = "DELETE FROM samples"
)

func (s store) Find() error {
	_ = driver.Gorm(nil, nil).Exec(findSQL).Error
	return driver.Gorm(nil, nil).Exec(findSQL).Error
}

func Delete() error { return driver.Gorm(nil, nil).Exec(deleteSQL).Error }
`),
			)

			require.Len(t, statements, 1)
			assert.Equal(t, "sample.delete", statements[0].name)
			assert.Equal(t, []string{rdbRoot + "/sample: sample.find: store.Find の中で findSQL を送る所が、1 つではなく 2 つある"}, problems)
		})

		t.Run("driver.Gorm から始まらない呼び出しと、同じ名前の別の定数は数えない", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

func (s store) Gorm(ctx, db any) store { return s }

const findSQL = "DELETE FROM samples"

func (s store) Find() error {
	{
		var driver store
		_ = driver.Gorm(nil, nil).Exec(findSQL).Error
	}
	_ = other.Exec(findSQL)
	const findSQL = "DELETE FROM others"
	return driver.Gorm(nil, nil).Exec(findSQL).Error
}
`))

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: store.Find の中で findSQL を送る所が、1 つではなく 0 つある")
		})

		t.Run("rdb の外の構造体で受けていれば、中身まで読んで理由を返す", func(t *testing.T) {
			t.Parallel()

			root := writeSample(t, ledger, `package sample

import "go-boilerplate/internal/boundary"

type store struct{}

const findSQL = "SELECT total FROM samples"

func (s store) Find() error {
	var row boundary.Message
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&row).Error
}
`)
			writeSource(t, root, "internal/boundary/boundary.go", "package boundary\n\ntype Message struct{ Total int64 }\n")
			writeSource(t, root, "internal/boundary/excluded.go",
				"//go:build never\n\npackage boundary\n\nimport _ \"go-boilerplate/internal/infrastructure/rdb/sample\"\n")

			statements, problems := loadFixedSQL(t, root)

			assert.Empty(t, statements)
			assert.Contains(t, problems,
				rdbRoot+"/sample: sample.find: 受ける構造体の Total に、gorm の column のタグが無いか、読み込みを止めるタグがある")
		})

		t.Run("Scan を持つ構造体でも、タグの無い公開のフィールドがあれば、理由を返す", func(t *testing.T) {
			t.Parallel()

			statements, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

type row struct {
	ID   int64 `+"`gorm:\"column:id\"`"+`
	Note string
}

func (r *row) Scan(src any) error { return nil }

const findSQL = "SELECT id FROM samples"

func (s store) Find() error {
	var r row
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&r).Error
}
`))

			assert.Empty(t, statements)
			assert.Contains(t, problems,
				rdbRoot+"/sample: sample.find: 受ける構造体の Note に、gorm の column のタグが無いか、読み込みを止めるタグがある")
		})

		t.Run("受ける構造体の埋め込みにタグがあれば、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

type Base struct {
	Total int64 `+"`gorm:\"column:total\"`"+`
}

const findSQL = "SELECT total FROM samples"

func (s store) Find() error {
	var row struct {
		Base `+"`gorm:\"->:false\"`"+`
	}
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&row).Error
}
`))

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: 受ける構造体の埋め込み Base に、タグがある")
		})

		t.Run("import した rdb の外のパッケージを読めなければ、理由を返す", func(t *testing.T) {
			t.Parallel()

			root := writeSample(t, ledger, `package sample

import "go-boilerplate/internal/boundary"

type store struct{}

const findSQL = "SELECT total FROM samples"

func (s store) Find() error {
	var row boundary.Message
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&row).Error
}
`)
			writeSource(t, root, "internal/boundary/boundary.go", "package boundary\n\ntype Message struct{\n")

			_, problems := loadFixedSQL(t, root)

			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], "internal/boundary: 読めない: ")
		})

		t.Run("受ける構造体に読み込みを止めるタグがあれば、理由を返す", func(t *testing.T) {
			t.Parallel()

			_, problems := loadFixedSQL(t, writeSample(t, ledger, `package sample

type store struct{}

type row struct {
	Total int64 `+"`gorm:\"column:total;->:false\"`"+`
}

const findSQL = "SELECT total FROM samples"

func (s store) Find() error {
	var r row
	return driver.Gorm(nil, nil).Raw(findSQL).Take(&r).Error
}
`))

			assert.Contains(t, problems,
				rdbRoot+"/sample: sample.find: 受ける構造体の Total に、gorm の column のタグが無いか、読み込みを止めるタグがある")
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

			assert.Contains(t, problems, rdbRoot+"/sample: sample.find: 受ける構造体の Total に、gorm の column のタグが無いか、読み込みを止めるタグがある")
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

package architest

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	observabilityMiddlewarePath = "go-boilerplate/internal/controller/httpstack/observability"
	idempotencyMiddlewarePath   = "go-boilerplate/internal/controller/httpstack/idempotency"

	strictGeneratedSource = `package gen

type CreateOrderParams struct {
	Limit int
}

type StrictServerInterface interface {
	// CreateOrder 注文を作る
	CreateOrder(ctx context.Context, request CreateOrderRequestObject) (CreateOrderResponseObject, error)
}

func NewStrictHandler(ssi StrictServerInterface, middlewares []StrictMiddlewareFunc) ServerInterface {
}

func (sh *strictHandler) CreateOrder(ctx *echo.Context) error {
	handler := func(ctx *echo.Context, request any) (any, error) {
		return sh.ssi.CreateOrder(ctx.Request().Context(), request.(CreateOrderRequestObject))
	}
	for _, middleware := range sh.middlewares {
		handler = middleware(handler, "CreateOrder")
	}
}
`
	strictObservability = "observabilitymw.StrictMiddleware[gen.StrictHandlerFunc](tf.Controller())"
	strictIdempotency   = "idempotencymw.StrictMiddleware[gen.StrictHandlerFunc]()"
)

var (
	strictImportRe       = regexp.MustCompile(`(?m)^\t(?:(\w+) )?"([^"]+)"`)
	strictBindHandlerRe  = regexp.MustCompile(`(?ms)^func BindHandler\(.*?^\}`)
	strictRegistrationRe = regexp.MustCompile(`\bRegisterHandlers\(\s*\w+,\s*\w+\.NewStrictHandler\(`)
	strictSliceRe        = regexp.MustCompile(`(?s)^\[\]\w+\.StrictMiddlewareFunc\{(.*\})$`)
	strictMiddlewareRe   = regexp.MustCompile(`(?s)^(\w+)\.StrictMiddleware\[[^\]]*\]\(\s*(.*?),?\s*\)$`)
	strictInterfaceRe    = regexp.MustCompile(`(?ms)^type StrictServerInterface interface \{\n.*?^\}`)
	strictDeclarationRe  = regexp.MustCompile(`(?m)^\t(\w+)\(`)
	strictOperationRe    = regexp.MustCompile(`(?ms)^func \(sh \*strictHandler\) (\w+)\(.*?^\}`)
)

type strictSource struct {
	file string
	src  string
}

type strictPackage struct {
	generated   string
	handwritten []strictSource
}

type strictMiddleware struct {
	path string
	args string
}

// TestStrictMiddlewareRegistration は、次の 2 つの集合が一致し、登録の中身が正しいことを検証する。
//
//	X: 生成コードに NewStrictHandler を持つパッケージ
//	Y: BindHandler が Strict Handler を登録しているパッケージ
//
// X ⊆ Y と登録の中身の照合は、ミドルウェアの渡し忘れを捕まえる。渡し忘れてもビルドは通り、
// Controller の span か冪等性だけが消える。Y ⊆ X は、生成コードの走査が空振りしていないことを確かめる。
// 操作の単位では、StrictServerInterface が宣言する操作のすべてに、ミドルウェアを通す実装があることを検証する。
func TestStrictMiddlewareRegistration(t *testing.T) {
	t.Parallel()

	root := handlerRoot(t)
	packages := map[string]*strictPackage{}
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return nil
		}
		src, readErr := pkgfs.OS{}.ReadFile(file)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(root, file)
		if relErr != nil {
			return relErr
		}
		addStrictSource(packages, filepath.ToSlash(rel), string(src))

		return nil
	})
	require.NoError(t, err)

	var violations []string
	strict := 0
	for name, pkg := range packages {
		if strings.Contains(pkg.generated, "func NewStrictHandler(") {
			strict++
		}
		for _, v := range strictViolations(*pkg) {
			violations = append(violations, name+": "+v)
		}
	}
	slices.Sort(violations)

	require.NotZero(t, strict, "Strict Handler の生成コードを 1 件も検出できない（走査の誤りを疑う）")
	assert.Empty(t, violations,
		"生成された Strict Handler の登録が正しくない。BindHandler で observabilitymw.StrictMiddleware を先頭に渡し、"+
			"Idempotency-Key を宣言する操作があれば、その後ろに idempotencymw.StrictMiddleware を渡すこと")
}

// addStrictSource は、handler のルートからの相対パス rel のソースを、それが属する handler のパッケージへ加えます。
func addStrictSource(packages map[string]*strictPackage, rel, src string) {
	dir, file := path.Dir(rel), path.Base(rel)
	generated := strings.HasSuffix(file, ".gen.go")
	if generated {
		dir = strings.TrimSuffix(dir, "/gen")
	}
	pkg := packages[dir]
	if pkg == nil {
		pkg = &strictPackage{}
		packages[dir] = pkg
	}
	if generated {
		pkg.generated += src + "\n"

		return
	}
	pkg.handwritten = append(pkg.handwritten, strictSource{file: file, src: src})
}

func strictViolations(pkg strictPackage) []string {
	var registrations [][]strictMiddleware
	var registered string
	calls := 0
	for _, source := range pkg.handwritten {
		calls += strings.Count(withoutComments(source.src), ".NewStrictHandler(")
		if found := strictRegistrations(source.src); len(found) > 0 {
			registrations = append(registrations, found...)
			registered = source.file
		}
	}
	if !strings.Contains(pkg.generated, "func NewStrictHandler(") {
		if calls > 0 {
			return []string{"生成コードに NewStrictHandler が無い"}
		}

		return nil
	}
	if calls != 1 || len(registrations) != 1 {
		return []string{fmt.Sprintf("BindHandler での登録が %d 件、NewStrictHandler の呼び出しが %d 件ある", len(registrations), calls)}
	}

	var violations []string
	for _, v := range middlewareViolations(registrations[0], declaresIdempotencyKey(pkg.generated)) {
		violations = append(violations, registered+": "+v)
	}
	for _, source := range pkg.handwritten {
		if usesOwnTracer(source, registered) {
			violations = append(violations, source.file+": ミドルウェアのほかに Controller のトレーサーを使っている")
		}
	}

	return append(violations, operationViolations(pkg.generated)...)
}

func usesOwnTracer(source strictSource, registered string) bool {
	allowed := 0
	if source.file == registered {
		allowed = 1
	}
	src := withoutComments(source.src)

	return strings.Contains(src, "LayerTracer") || strings.Count(src, ".Controller()") > allowed
}

func middlewareViolations(middlewares []strictMiddleware, idempotent bool) []string {
	count := func(importPath string) int {
		n := 0
		for _, m := range middlewares {
			if m.path == importPath {
				n++
			}
		}

		return n
	}

	var violations []string
	want := strictMiddleware{path: observabilityMiddlewarePath, args: "tf.Controller()"}
	if len(middlewares) == 0 || middlewares[0] != want || count(want.path) != 1 {
		violations = append(violations, "観測のミドルウェアが、tf.Controller() を引数に先頭に 1 回だけ並んでいない")
	}
	if idempotent && count(idempotencyMiddlewarePath) != 1 {
		violations = append(violations, "Idempotency-Key を宣言する操作があるのに、冪等性のミドルウェアが 1 回だけ並んでいない")
	}

	return violations
}

func declaresIdempotencyKey(generated string) bool {
	marked := map[string]string{}
	collectMarkedParams(strings.Split(generated, "\n"), "", marked)

	return len(marked) > 0
}

func operationViolations(generated string) []string {
	implementations := map[string]string{}
	for _, m := range strictOperationRe.FindAllStringSubmatch(generated, -1) {
		implementations[m[1]] = m[0]
	}
	declared := strictDeclarationRe.FindAllStringSubmatch(strictInterfaceRe.FindString(generated), -1)
	if len(declared) == 0 {
		return []string{"生成コードの StrictServerInterface から操作を 1 件も検出できない（走査の誤りを疑う）"}
	}

	var violations []string
	for _, m := range declared {
		op := m[1]
		if !strings.Contains(implementations[op], "sh.ssi."+op+"(ctx.Request().Context()") ||
			!strings.Contains(implementations[op], `handler = middleware(handler, "`+op+`")`) {
			violations = append(violations, op+" の実装が、生成コードの中でミドルウェアと合わない")
		}
	}

	return violations
}

// strictRegistrations は、StrictMiddlewareFunc のスライスのリテラルをその場で渡す登録だけを読みます。
// ほかの式を渡す登録は、ミドルウェアが 1 つも無いものとして返します。
func strictRegistrations(src string) [][]strictMiddleware {
	src = withoutComments(src)
	imports := map[string]string{}
	for _, m := range strictImportRe.FindAllStringSubmatch(src, -1) {
		name := m[1]
		if name == "" {
			name = m[2][strings.LastIndex(m[2], "/")+1:]
		}
		imports[name] = m[2]
	}

	var registrations [][]strictMiddleware
	for _, body := range strictBindHandlerRe.FindAllString(src, -1) {
		for _, at := range strictRegistrationRe.FindAllStringIndex(body, -1) {
			registrations = append(registrations, literalMiddlewares(topLevelArguments(body[at[1]:]), imports))
		}
	}

	return registrations
}

func literalMiddlewares(args []string, imports map[string]string) []strictMiddleware {
	if len(args) < 2 {
		return nil
	}
	m := strictSliceRe.FindStringSubmatch(args[1])
	if m == nil {
		return nil
	}

	var middlewares []strictMiddleware
	for _, element := range topLevelArguments(m[1]) {
		middlewares = append(middlewares, parseStrictMiddleware(element, imports))
	}

	return middlewares
}

func parseStrictMiddleware(element string, imports map[string]string) strictMiddleware {
	m := strictMiddlewareRe.FindStringSubmatch(element)
	if m == nil {
		return strictMiddleware{args: element}
	}

	return strictMiddleware{path: imports[m[1]], args: m[2]}
}

// topLevelArguments は、文字列の中の括弧とカンマも区切りとして数えます。
func topLevelArguments(src string) []string {
	var args []string
	depth, start := 0, 0
	add := func(end int) {
		if arg := strings.TrimSpace(src[start:end]); arg != "" {
			args = append(args, arg)
		}
		start = end + 1
	}
	for i, r := range src {
		switch {
		case strings.ContainsRune("([{", r):
			depth++
		case strings.ContainsRune(")]}", r) && depth == 0:
			add(i)

			return args
		case strings.ContainsRune(")]}", r):
			depth--
		case r == ',' && depth == 0:
			add(i)
		}
	}

	return args
}

func strictHandlerSource(middlewares ...string) string {
	slot := "nil"
	if len(middlewares) > 0 {
		slot = "[]gen.StrictMiddlewareFunc{\n\t\t" + strings.Join(middlewares, ",\n\t\t") + ",\n\t}"
	}

	return `package orders

import (
	"go-boilerplate/internal/controller/handler/v1/orders/gen"
	idempotencymw "` + idempotencyMiddlewarePath + `"
	observabilitymw "` + observabilityMiddlewarePath + `"
	"go-boilerplate/internal/observability"
)

func BindHandler(e *echo.Echo, tf observability.TracerFactory, uc order.Usecase) {
	gen.RegisterHandlers(e, gen.NewStrictHandler(&server{
		uc: uc, idem: idempotency.Deps{},
	}, ` + slot + `))
}
`
}

func Test_strictViolations(t *testing.T) {
	t.Parallel()

	idempotent := strings.Replace(strictGeneratedSource, "Limit int", "IdempotencyKey *string", 1)
	violationsOf := func(generated string, handwritten ...string) []string {
		pkg := strictPackage{generated: generated}
		for i, src := range handwritten {
			pkg.handwritten = append(pkg.handwritten, strictSource{file: fmt.Sprintf("%d.go", i), src: src})
		}

		return strictViolations(pkg)
	}
	const (
		wrongObservability = "0.go: 観測のミドルウェアが、tf.Controller() を引数に先頭に 1 回だけ並んでいない"
		wrongIdempotency   = "0.go: Idempotency-Key を宣言する操作があるのに、冪等性のミドルウェアが 1 回だけ並んでいない"
		extraTracer        = ": ミドルウェアのほかに Controller のトレーサーを使っている"
		wrongOperation     = "CreateOrder の実装が、生成コードの中でミドルウェアと合わない"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Idempotency-Keyの宣言が無ければ観測だけで通る", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, violationsOf(strictGeneratedSource, strictHandlerSource(strictObservability)))
		})

		t.Run("Idempotency-Keyの宣言があれば観測の後ろの冪等性まで見て通る", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, violationsOf(idempotent, strictHandlerSource(strictObservability, strictIdempotency)))
		})

		t.Run("引数ごとに改行した登録も読む", func(t *testing.T) {
			t.Parallel()

			src := strings.NewReplacer(
				"(e, gen.New", "(\n\t\te,\n\t\tgen.New", "(tf.Controller())", "(\n\t\t\ttf.Controller(),\n\t\t)",
			).Replace(strictHandlerSource(strictObservability))

			require.Contains(t, src, "RegisterHandlers(\n\t\te,\n")
			require.Contains(t, src, "(\n\t\t\ttf.Controller(),\n")
			assert.Empty(t, violationsOf(strictGeneratedSource, src))
		})

		t.Run("Strict Handlerを使わないパッケージは対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, violationsOf("package gen\n", "package metrics\n\ntype server struct {\n\ttracer observability.LayerTracer\n}\n"))
		})

		t.Run("コメントの中のトレーサーは数えない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, violationsOf(strictGeneratedSource,
				strictHandlerSource(strictObservability), "package orders\n\n// LayerTracer は使わない。\nvar limit = 1 // tf.Controller() も呼ばない。\n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ミドルウェアを渡さない登録を見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{wrongObservability, wrongIdempotency}, violationsOf(idempotent, strictHandlerSource()))
		})

		t.Run("冪等性の抜けを見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{wrongIdempotency}, violationsOf(idempotent, strictHandlerSource(strictObservability)))
		})

		t.Run("リテラルを切り詰めて渡す登録と変数で渡す登録を見つける", func(t *testing.T) {
			t.Parallel()

			literal := strictHandlerSource(strictObservability, strictIdempotency)
			sliced := strings.Replace(literal, ",\n\t}))", ",\n\t}[:1]))", 1)
			variable := strings.Replace(strictHandlerSource(), "nil))", "middlewares))", 1)
			require.NotEqual(t, literal, sliced)
			require.Contains(t, variable, ", middlewares))")

			assert.Equal(t, []string{wrongObservability, wrongIdempotency}, violationsOf(idempotent, sliced))
			assert.Equal(t, []string{wrongObservability, wrongIdempotency}, violationsOf(idempotent, variable))
		})

		t.Run("冪等性が先頭にある順を見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{wrongObservability},
				violationsOf(idempotent, strictHandlerSource(strictIdempotency, strictObservability)))
		})

		t.Run("観測を2回渡す登録を見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{wrongObservability, "0.go" + extraTracer},
				violationsOf(strictGeneratedSource, strictHandlerSource(strictObservability, strictObservability)))
		})

		t.Run("別名が同じでも観測でないパッケージなら見つける", func(t *testing.T) {
			t.Parallel()

			src := strings.Replace(strictHandlerSource(strictObservability), observabilityMiddlewarePath, "example.com/other", 1)

			assert.Equal(t, []string{wrongObservability}, violationsOf(strictGeneratedSource, src))
		})

		t.Run("引数がtf.Controller()でない観測を見つける", func(t *testing.T) {
			t.Parallel()

			middleware := strings.Replace(strictObservability, "tf.Controller()", "tf.Usecase()", 1)

			assert.Equal(t, []string{wrongObservability}, violationsOf(strictGeneratedSource, strictHandlerSource(middleware)))
		})

		t.Run("同じパッケージの別ファイルに残るトレーサーを見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"1.go" + extraTracer}, violationsOf(strictGeneratedSource,
				strictHandlerSource(strictObservability), "package orders\n\nvar tracer observability.LayerTracer\n"))
		})

		t.Run("BindHandlerの外の登録と登録の重複を見つける", func(t *testing.T) {
			t.Parallel()

			registered := strictHandlerSource(strictObservability)
			outside := strings.Replace(registered, "func BindHandler(", "func bind(", 1)

			assert.Equal(t, []string{"BindHandler での登録が 0 件、NewStrictHandler の呼び出しが 1 件ある"},
				violationsOf(strictGeneratedSource, outside))
			assert.Equal(t, []string{"BindHandler での登録が 2 件、NewStrictHandler の呼び出しが 2 件ある"},
				violationsOf(strictGeneratedSource, registered, registered))
		})

		t.Run("登録があるのに生成コードを読めていないことを見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"生成コードに NewStrictHandler が無い"}, violationsOf("", strictHandlerSource(strictObservability)))
		})

		t.Run("宣言された操作の実装を読めていないことを見つける", func(t *testing.T) {
			t.Parallel()

			handler := strictHandlerSource(strictObservability)
			receiver := strings.Replace(strictGeneratedSource, "(sh *strictHandler)", "(h *strictHandler)", 1)
			parameter := strings.Replace(receiver, "CreateOrder(ctx context.Context", "CreateOrder(requestCtx context.Context", 1)
			require.NotEqual(t, receiver, parameter)
			undeclared := strings.Replace(strictGeneratedSource, "type StrictServerInterface", "type Renamed", 1)

			assert.Equal(t, []string{wrongOperation}, violationsOf(receiver, handler))
			assert.Equal(t, []string{wrongOperation}, violationsOf(parameter, handler))
			assert.Equal(t, []string{"生成コードの StrictServerInterface から操作を 1 件も検出できない（走査の誤りを疑う）"},
				violationsOf(undeclared, handler))
		})

		t.Run("ミドルウェアへ渡す名前とContextの取り方の変化を見つける", func(t *testing.T) {
			t.Parallel()

			handler := strictHandlerSource(strictObservability)
			renamed := strings.Replace(strictGeneratedSource, `handler, "CreateOrder"`, `handler, "createOrder"`, 1)
			discarded := strings.Replace(strictGeneratedSource, "handler = middleware(", "_ = middleware(", 1)
			captured := strings.Replace(strictGeneratedSource, "(ctx.Request().Context(), request", "(requestCtx, request", 1)

			assert.Equal(t, []string{wrongOperation}, violationsOf(renamed, handler))
			assert.Equal(t, []string{wrongOperation}, violationsOf(captured, handler))
			assert.Equal(t, []string{wrongOperation}, violationsOf(discarded, handler))
		})
	})
}

func Test_addStrictSource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成コードと手書きのソースを同じhandlerのパッケージへまとめる", func(t *testing.T) {
			t.Parallel()

			packages := map[string]*strictPackage{}
			addStrictSource(packages, "v1/orders/gen/server.gen.go", "server")
			addStrictSource(packages, "v1/orders/gen/type.gen.go", "type")
			addStrictSource(packages, "v1/orders/orders_handler.go", "handler")
			addStrictSource(packages, "v1/orders/detail/detail_handler.go", "detail")

			assert.Equal(t, map[string]*strictPackage{
				"v1/orders":        {generated: "server\ntype\n", handwritten: []strictSource{{file: "orders_handler.go", src: "handler"}}},
				"v1/orders/detail": {handwritten: []strictSource{{file: "detail_handler.go", src: "detail"}}},
			}, packages)
		})
	})
}

func Test_topLevelArguments(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子の外のカンマで分け、対応する閉じ括弧で止まる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"&server{a: 1, b: f(2, 3)}", "[]F{x[T](y), z}"},
				topLevelArguments("&server{a: 1, b: f(2, 3)}, []F{x[T](y), z}), other"))
		})

		t.Run("末尾のカンマの後に空の要素を作らない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b"}, topLevelArguments("\n\ta,\n\tb,\n}"))
		})
	})
}

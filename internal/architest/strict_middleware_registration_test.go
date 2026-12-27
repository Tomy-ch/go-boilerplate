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
	strictRegistrationRe = regexp.MustCompile(`\bRegisterHandlers\(\w+, \w+\.NewStrictHandler\(`)
	strictMiddlewareRe   = regexp.MustCompile(`^(\w+)\.StrictMiddleware\[[^\]]*\]\((.*)\)$`)
	strictOperationRe    = regexp.MustCompile(`(?ms)^func \(sh \*strictHandler\) (\w+)\(.*?^\}`)
	strictCommentRe      = regexp.MustCompile(`(?m)^\s*//.*$`)
)

// strictPackage は、handler の 1 パッケージを照合する材料です。
type strictPackage struct {
	generated   string
	handwritten []string
}

// strictMiddleware は、登録に並ぶミドルウェアを import のパスと引数で表したものです。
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
	pkg.handwritten = append(pkg.handwritten, src)
}

// strictViolations は、1 パッケージの登録の誤りを列挙します。
func strictViolations(pkg strictPackage) []string {
	handwritten := strictCommentRe.ReplaceAllString(strings.Join(pkg.handwritten, "\n"), "")
	calls := strings.Count(handwritten, ".NewStrictHandler(")
	if !strings.Contains(pkg.generated, "func NewStrictHandler(") {
		if calls > 0 {
			return []string{"生成コードに NewStrictHandler が無い"}
		}

		return nil
	}

	var registrations [][]strictMiddleware
	for _, src := range pkg.handwritten {
		registrations = append(registrations, strictRegistrations(src)...)
	}
	if calls != 1 || len(registrations) != 1 {
		return []string{fmt.Sprintf("BindHandler での登録が %d 件、NewStrictHandler の呼び出しが %d 件ある", len(registrations), calls)}
	}

	violations := middlewareViolations(registrations[0], declaresIdempotencyKey(pkg.generated))
	if strings.Contains(handwritten, "LayerTracer") || strings.Count(handwritten, ".Controller()") > 1 {
		violations = append(violations, "ミドルウェアのほかに Controller のトレーサーを使っている")
	}
	for _, op := range mismatchedStrictOperations(pkg.generated) {
		violations = append(violations, op+" の名前か Context が、生成コードの中でミドルウェアと合わない")
	}

	return violations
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

// mismatchedStrictOperations は、ミドルウェアへ渡す名前が操作名と違うか、
// ミドルウェアが差し替えた Request から Context を取らない操作を返します。
func mismatchedStrictOperations(generated string) []string {
	var mismatched []string
	for _, m := range strictOperationRe.FindAllStringSubmatch(generated, -1) {
		block, op := m[0], m[1]
		if !strings.Contains(block, "sh.ssi."+op+"(ctx.Request().Context()") ||
			!strings.Contains(block, `middleware(handler, "`+op+`")`) {
			mismatched = append(mismatched, op)
		}
	}

	return mismatched
}

// strictRegistrations は、src の BindHandler が登録する Strict Handler ごとに、渡しているミドルウェアを並びの順で返します。
func strictRegistrations(src string) [][]strictMiddleware {
	src = strictCommentRe.ReplaceAllString(src, "")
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
			args := topLevelArguments(body[at[1]:])
			middlewares := []strictMiddleware{}
			if len(args) > 1 {
				_, elements, _ := strings.Cut(args[1], "{")
				for _, element := range topLevelArguments(elements) {
					middlewares = append(middlewares, parseStrictMiddleware(element, imports))
				}
			}
			registrations = append(registrations, middlewares)
		}
	}

	return registrations
}

// parseStrictMiddleware は、StrictMiddleware の呼び出しでない要素を、パスの無い値として返します。
func parseStrictMiddleware(element string, imports map[string]string) strictMiddleware {
	m := strictMiddlewareRe.FindStringSubmatch(element)
	if m == nil {
		return strictMiddleware{args: element}
	}

	return strictMiddleware{path: imports[m[1]], args: m[2]}
}

// topLevelArguments は、開き括弧の直後から始まる src を、対応する閉じ括弧まで、入れ子の外のカンマで分けます。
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
		return strictViolations(strictPackage{generated: generated, handwritten: handwritten})
	}
	const (
		wrongObservability = "観測のミドルウェアが、tf.Controller() を引数に先頭に 1 回だけ並んでいない"
		wrongIdempotency   = "Idempotency-Key を宣言する操作があるのに、冪等性のミドルウェアが 1 回だけ並んでいない"
		extraTracer        = "ミドルウェアのほかに Controller のトレーサーを使っている"
		wrongOperation     = "CreateOrder の名前か Context が、生成コードの中でミドルウェアと合わない"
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

		t.Run("Strict Handlerを使わないパッケージは対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, violationsOf("package gen\n", "package metrics\n\ntype server struct {\n\ttracer observability.LayerTracer\n}\n"))
		})

		t.Run("コメントの中のトレーサーは数えない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, violationsOf(strictGeneratedSource,
				strictHandlerSource(strictObservability), "package orders\n\n// LayerTracer は使わない。tf.Controller() も呼ばない。\n"))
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

		t.Run("冪等性が先頭にある順を見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{wrongObservability},
				violationsOf(idempotent, strictHandlerSource(strictIdempotency, strictObservability)))
		})

		t.Run("観測を2回渡す登録を見つける", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{wrongObservability, extraTracer},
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

			assert.Equal(t, []string{extraTracer}, violationsOf(strictGeneratedSource,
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

		t.Run("ミドルウェアへ渡す名前とContextの取り方の変化を見つける", func(t *testing.T) {
			t.Parallel()

			handler := strictHandlerSource(strictObservability)
			renamed := strings.Replace(strictGeneratedSource, `handler, "CreateOrder"`, `handler, "createOrder"`, 1)
			captured := strings.Replace(strictGeneratedSource, "(ctx.Request().Context(), request", "(requestCtx, request", 1)

			assert.Equal(t, []string{wrongOperation}, violationsOf(renamed, handler))
			assert.Equal(t, []string{wrongOperation}, violationsOf(captured, handler))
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
				"v1/orders":        {generated: "server\ntype\n", handwritten: []string{"handler"}},
				"v1/orders/detail": {handwritten: []string{"detail"}},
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

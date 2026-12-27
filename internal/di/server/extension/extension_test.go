package extension

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"go-boilerplate/internal/logging"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// orderTagMiddleware は X-Order ヘッダへ tag を追記するミドルウェアを返します（適用順序の検証用）。
func orderTagMiddleware(tag string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Response().Header().Add("X-Order", tag)
			return next(c)
		}
	}
}

// serveRootAndOrder は / へ1回リクエストし、積まれた X-Order ヘッダの並びを返します。
func serveRootAndOrder(t *testing.T, e *echo.Echo) []string {
	t.Helper()
	e.GET("/", func(c *echo.Context) error { return c.String(http.StatusOK, "ok") })
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Header()["X-Order"]
}

// noopMiddleware は素通しのミドルウェアです（Priority 重複検証などで中身が不要な場合に使用）。
func noopMiddleware(next echo.HandlerFunc) echo.HandlerFunc { return next }

func TestApplyPreMiddlewares(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("優先度順にPreミドルウェアが適用される", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			mws := []PreMiddleware{
				{Name: "B", Priority: 2, Middleware: orderTagMiddleware("B")},
				{Name: "A", Priority: 1, Middleware: orderTagMiddleware("A")},
			}

			require.NoError(t, ApplyPreMiddlewares(e, logging.NewTestLogger(t), mws))
			assert.Equal(t, []string{"A", "B"}, serveRootAndOrder(t, e))
		})

		t.Run("適用のログのcallerはApplyPreMiddlewaresを指す", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLoggerWithCaller(t)
			mws := []PreMiddleware{{Name: "A", Priority: 1, Middleware: noopMiddleware}}

			require.NoError(t, ApplyPreMiddlewares(echo.New(), logger, mws))
			require.Equal(t, 2, logs.Len())
			for _, entry := range logs.All() {
				assert.Regexp(t, `/extension\.ApplyPreMiddlewares$`, entry.Caller.Function)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("優先度が重複する場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			mws := []PreMiddleware{
				{Name: "pre1", Priority: 1, Middleware: noopMiddleware},
				{Name: "pre2", Priority: 1, Middleware: noopMiddleware},
			}

			err := ApplyPreMiddlewares(echo.New(), logging.NewTestLogger(t), mws)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "priority")
		})
	})
}

func TestApplyUseMiddlewares(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("優先度順にUseミドルウェアが適用される", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			mws := []UseMiddleware{
				{Name: "B", Priority: 2, Middleware: orderTagMiddleware("B")},
				{Name: "A", Priority: 1, Middleware: orderTagMiddleware("A")},
			}

			require.NoError(t, ApplyUseMiddlewares(e, logging.NewTestLogger(t), mws))
			assert.Equal(t, []string{"A", "B"}, serveRootAndOrder(t, e))
		})

		t.Run("適用のログのcallerはApplyUseMiddlewaresを指す", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLoggerWithCaller(t)
			mws := []UseMiddleware{{Name: "A", Priority: 1, Middleware: noopMiddleware}}

			require.NoError(t, ApplyUseMiddlewares(echo.New(), logger, mws))
			require.Equal(t, 2, logs.Len())
			for _, entry := range logs.All() {
				assert.Regexp(t, `/extension\.ApplyUseMiddlewares$`, entry.Caller.Function)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("優先度が重複する場合はエラーを返す", func(t *testing.T) {
			t.Parallel()

			dup := []UseMiddleware{
				{Name: "A", Priority: 1, Middleware: noopMiddleware},
				{Name: "B", Priority: 1, Middleware: noopMiddleware},
			}

			err := ApplyUseMiddlewares(echo.New(), logging.NewTestLogger(t), dup)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "priority")
		})
	})
}

func TestApplyConfigurators(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Configuratorが適用されルートが登録される", func(t *testing.T) {
			t.Parallel()

			e := echo.New()

			cfg := func(e *echo.Echo) {
				e.GET("/cfg", func(c *echo.Context) error {
					c.Response().Header().Set("X-Cfg", "yes")
					return c.NoContent(http.StatusNoContent)
				})
			}

			ApplyConfigurators(e, logging.NewTestLogger(t), []SrvCfg{{Name: "cfg", Config: cfg}})

			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/cfg", nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNoContent, rec.Code)
			assert.Equal(t, "yes", rec.Header().Get("X-Cfg"))
		})

		t.Run("適用のログのcallerはApplyConfiguratorsの呼び出し元を指す", func(t *testing.T) {
			t.Parallel()

			logger, logs := logging.NewObservedTestLoggerWithCaller(t)

			cfgs := []SrvCfg{{Name: "cfg", Config: func(*echo.Echo) {}}}

			_, file, line, ok := runtime.Caller(0)
			require.True(t, ok)
			ApplyConfigurators(echo.New(), logger, cfgs)

			require.Equal(t, 2, logs.Len())
			assert.Equal(t, map[string]any{"count": int64(1)}, logs.All()[0].ContextMap())
			assert.Equal(t, map[string]any{"configurator": "cfg"}, logs.All()[1].ContextMap())
			for _, entry := range logs.All() {
				assert.Equal(t, file, entry.Caller.File)
				assert.Equal(t, line+2, entry.Caller.Line)
			}
		})
	})
}

func TestApplyExtends(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Pre/Use/Cfgが統合的に適用される", func(t *testing.T) {
			t.Parallel()

			e := echo.New()

			pre := func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c *echo.Context) error {
					c.Response().Header().Set("X-Pre", "ok")
					return next(c)
				}
			}
			use := func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c *echo.Context) error {
					c.Response().Header().Add("X-Use", "1")
					return next(c)
				}
			}
			cfg := func(e *echo.Echo) {
				e.GET("/ext", func(c *echo.Context) error {
					return c.String(http.StatusOK, "done")
				})
			}

			extends := ServerExtends{
				PreList: []PreMiddleware{{Name: "pre1", Priority: 0, Middleware: pre}},
				UseList: []UseMiddleware{{Name: "use1", Priority: 0, Middleware: use}},
				CfgList: []SrvCfg{{Name: "cfg", Config: cfg}},
			}

			applied, err := ApplyExtends(e, logging.NewTestLogger(t), extends)
			require.NoError(t, err)
			assert.NotNil(t, applied)

			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/ext", nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, "ok", rec.Header().Get("X-Pre"))
			assert.Equal(t, "1", rec.Header().Get("X-Use"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UseMiddlewareのPriority重複はエラーになりappliedがnil", func(t *testing.T) {
			t.Parallel()

			e := echo.New()

			extends := ServerExtends{
				UseList: []UseMiddleware{
					{Name: "mw1", Priority: 1, Middleware: func(next echo.HandlerFunc) echo.HandlerFunc { return next }},
					{Name: "mw2", Priority: 1, Middleware: func(next echo.HandlerFunc) echo.HandlerFunc { return next }},
				},
			}

			applied, err := ApplyExtends(e, logging.NewTestLogger(t), extends)
			require.Error(t, err)
			assert.Nil(t, applied)
		})

		t.Run("PreMiddlewareのPriority重複はエラーになりappliedがnil", func(t *testing.T) {
			t.Parallel()

			e := echo.New()

			extends := ServerExtends{
				PreList: []PreMiddleware{
					{Name: "pre1", Priority: 1, Middleware: func(next echo.HandlerFunc) echo.HandlerFunc { return next }},
					{Name: "pre2", Priority: 1, Middleware: func(next echo.HandlerFunc) echo.HandlerFunc { return next }},
				},
			}

			applied, err := ApplyExtends(e, logging.NewTestLogger(t), extends)
			require.Error(t, err)
			assert.Nil(t, applied)
		})
	})
}

func TestApplyFunctions_HandleEmptySlices_NoPanic(t *testing.T) {
	t.Parallel()

	e := echo.New()
	err := ApplyPreMiddlewares(e, logging.NewTestLogger(t), nil)
	require.NoError(t, err)
	err = ApplyUseMiddlewares(e, logging.NewTestLogger(t), nil)
	require.NoError(t, err)
	ApplyConfigurators(e, logging.NewTestLogger(t), nil)

	e.GET("/ok", func(c *echo.Context) error { return c.String(http.StatusOK, "ok") })
	ctx := context.Background()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/ok", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func Test_applyMiddlewares(t *testing.T) {
	t.Parallel()

	// markMiddleware は、apply へ渡された際に自身の名前を order へ記録するミドルウェアを返す。
	markMiddleware := func(order *[]string, name string) echo.MiddlewareFunc {
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			*order = append(*order, name)
			return next
		}
	}
	// recorder は、受け取ったミドルウェアを適用順に評価する apply 関数を返す。
	recorder := func(order *[]string) func(...echo.MiddlewareFunc) {
		return func(mws ...echo.MiddlewareFunc) {
			for _, mw := range mws {
				mw(nil)
			}
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言順によらず priority 昇順で適用する", func(t *testing.T) {
			t.Parallel()

			var order []string
			mws := []middlewareEntry{
				{name: "C", priority: 30, middleware: markMiddleware(&order, "C")},
				{name: "A", priority: 10, middleware: markMiddleware(&order, "A")},
				{name: "B", priority: 20, middleware: markMiddleware(&order, "B")},
			}

			err := applyMiddlewares(logging.NewTestLogger(t), "use", mws, recorder(&order))

			require.NoError(t, err)
			assert.Equal(t, []string{"A", "B", "C"}, order)
		})

		t.Run("ミドルウェアが 0 件の場合は何も適用せずエラーも返さない", func(t *testing.T) {
			t.Parallel()

			var order []string

			err := applyMiddlewares(logging.NewTestLogger(t), "pre", nil, recorder(&order))

			require.NoError(t, err)
			assert.Empty(t, order)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("priority が重複する場合は 1 件も適用せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			var order []string
			mws := []middlewareEntry{
				{name: "A", priority: 10, middleware: markMiddleware(&order, "A")},
				{name: "B", priority: 10, middleware: markMiddleware(&order, "B")},
			}

			err := applyMiddlewares(logging.NewTestLogger(t), "use", mws, recorder(&order))

			require.ErrorIs(t, err, errDuplicateMiddlewarePriority)
			assert.Empty(t, order) // 検証を通過する前に適用が始まっていないこと
		})
	})
}

func Test_validatePriorityConflicts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("priority がユニークならエラーなし", func(t *testing.T) {
			t.Parallel()

			mws := []middlewareEntry{
				{name: "A", priority: 10},
				{name: "B", priority: 20},
				{name: "C", priority: 30},
			}

			err := validatePriorityConflicts("use", mws)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ priority が複数あればエラー", func(t *testing.T) {
			t.Parallel()

			mws := []middlewareEntry{
				{name: "A", priority: 10},
				{name: "B", priority: 20},
				{name: "C", priority: 20},
			}

			err := validatePriorityConflicts("use", mws)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "priority=20")
			assert.Contains(t, err.Error(), "B")
			assert.Contains(t, err.Error(), "C")
		})

		t.Run("kind 種別がエラー文言へ反映されること", func(t *testing.T) {
			t.Parallel()

			mws := []middlewareEntry{
				{name: "A", priority: 1},
				{name: "B", priority: 1},
			}

			preErr := validatePriorityConflicts("pre", mws)
			require.ErrorIs(t, preErr, errDuplicateMiddlewarePriority)
			require.ErrorContains(t, preErr, "pre")

			useErr := validatePriorityConflicts("use", mws)
			require.ErrorIs(t, useErr, errDuplicateMiddlewarePriority)
			require.ErrorContains(t, useErr, "use")
		})
	})
}

func Test_extractPriorityConflicts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("重複なしの場合は空スライスを返す", func(t *testing.T) {
			t.Parallel()

			input := map[int][]string{
				1: {"A"},
				2: {"B"},
				3: {"C"},
			}

			got := extractPriorityConflicts(input)
			require.Empty(t, got)
		})

		t.Run("重複がある場合はそのpriorityのみ返す", func(t *testing.T) {
			t.Parallel()

			input := map[int][]string{
				1: {"A", "B"}, // ★ 重複
				2: {"C"},
			}

			got := extractPriorityConflicts(input)

			require.Len(t, got, 1)
			assert.Contains(t, got[0], "priority=1")
			assert.Contains(t, got[0], "[A B]") // names の出力
		})

		t.Run("複数のpriorityが重複している場合は複数返す", func(t *testing.T) {
			t.Parallel()

			input := map[int][]string{
				1: {"A", "B"}, // ★ 重複
				2: {"C"},
				3: {"X", "Y", "Z"}, // ★ 重複
			}

			got := extractPriorityConflicts(input)

			require.Len(t, got, 2)
			assert.Contains(t, got[0], "priority=")
			assert.Contains(t, got[1], "priority=")

			// priority=1 が含まれていること
			assert.True(t, containsSubstring(got, "priority=1"))
			// priority=3 が含まれていること
			assert.True(t, containsSubstring(got, "priority=3"))
		})

		t.Run("names が3つ以上の場合でも正しくフォーマットされる", func(t *testing.T) {
			t.Parallel()

			input := map[int][]string{
				5: {"A", "B", "C"},
			}

			got := extractPriorityConflicts(input)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "priority=5")
			assert.Contains(t, got[0], "[A B C]")
		})
	})
}

// ヘルパー: スライス内に部分文字列を含む要素があるか判定
func containsSubstring(list []string, substr string) bool {
	for _, v := range list {
		if strings.Contains(v, substr) {
			return true
		}
	}
	return false
}

package architest

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fxPopulateCall = "fx.Populate("
	fxNewCall      = "fx.New("
)

// TestFxPopulateHasConstructionErrorGuard は、fx.Populate を使う production code の関数が、populate 対象を
// 参照する前に構築エラーを検査していることを機械検証する。
//
// fx.Populate は fx.New 時点の invoke であり、グラフ構築が失敗すると対象は nil のまま残る。
// そのまま参照すれば nil 参照で落ちる。fx.App.Start がエラーを短絡して返すため「Start を先に
// 呼んでいる限り安全」という状態は成立しうるが、それは実装順序という暗黙の前提にすぎず、
// コンパイラも lint も守らない。参照より前に構築エラーを検査する形を構造として固定し、
// 呼び出し箇所ごとに防御の有無が割れないようにする。
//
// 走査前にコメントと raw string の中身を落とし、字面の一致で誤検出しないようにしている。
// 解析できるのは populate 対象が `&識別子` の直接形で、かつ fx.New の戻り値を変数で受けている
// 呼び出しに限る。それ以外（`fx.Annotate` 等で包んだ形）は対象を一意に特定できないため検査せず、
// 見送った件数をログに出してカバー範囲が黙って狭まらないようにする。
// _test.go はテストが構築失敗を注入して検証する正当な用法のため対象外。
func TestFxPopulateHasConstructionErrorGuard(t *testing.T) {
	t.Parallel()

	var violations []string
	sites, analyzed := 0, 0

	for _, root := range moduleSubdirs(t, "internal", "cmd") {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, rerr := pkgfs.OS{}.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			lines := strings.Split(string(src), "\n")
			if isGeneratedGo(path, lines) {
				return nil
			}
			found, done, unguarded := collectUnguardedFxPopulate(lines, path)
			sites += found
			analyzed += done
			violations = append(violations, unguarded...)
			return nil
		})
		require.NoError(t, err)
	}

	require.NotZero(t, analyzed, "解析できた fx.Populate が 0 件（moduleSubdirs のルート解決を疑う）")

	sort.Strings(violations)
	for _, v := range violations {
		t.Log("unguarded fx.Populate: " + v)
	}
	t.Logf("fx.Populate 呼び出し数: %d / 解析対象: %d / 解析対象外: %d / violations: %d",
		sites, analyzed, sites-analyzed, len(violations))

	require.Empty(t, violations,
		"fx.Populate の対象を構築エラーの検査より前に参照している。populate 対象に触れる前に "+
			"`if err := app.Err(); err != nil { ... }` で構築エラーを返すこと。")
}

// collectUnguardedFxPopulate は、gofmt 済みソースの行列から fx.Populate の呼び出し数・そのうち
// 解析できた数・populate 対象を構築エラーの検査より前に参照している箇所
// （`file:line: 該当行` 形式）を返します。
//
// 参照ごとに、それを囲む最も内側の関数リテラル（無ければ fx.Populate の直後）から参照までの間に
// ガードがあるかを見ます。start / stop のように独立して呼ばれうるクロージャが複数ある場合、
// 一方のガードは他方をカバーしないため、クロージャ単位で判定します。
// 同じクロージャ内の複数参照は同一の欠落なので、最初の 1 件だけを報告します。
func collectUnguardedFxPopulate(lines []string, file string) (int, int, []string) {
	code := stripCommentsAndRawStrings(lines)

	var violations []string
	sites, analyzed := 0, 0

	for i, line := range code {
		if !strings.Contains(line, fxPopulateCall) {
			continue
		}
		sites++

		end := funcEndLine(code, i)

		call, callEnd := joinCall(code, i, fxPopulateCall)
		names := populatedNames(call)
		appVar, newAt := fxNewSite(code, funcStartLine(code, i), end)
		if len(names) == 0 || appVar == "" {
			continue
		}
		analyzed++

		// fx.Populate は fx.New の引数なので、対象名は構築式そのものにも現れる。
		// 走査は構築式が閉じた後から始め、引数の記述を参照と取り違えないようにする。
		_, newEnd := joinCall(code, newAt, fxNewCall)
		scanFrom := max(callEnd, newEnd)

		violations = append(violations, unguardedUses(code, lines, file, scanFrom, end, appVar, names)...)
	}

	return sites, analyzed, violations
}

// unguardedUses は、fx.Populate（populateAt 行）から関数終端 end までの間で、
// ガード（`<appVar>.Err()`）に先行されていない populate 対象の参照を列挙します。
func unguardedUses(code, lines []string, file string, populateAt, end int, appVar string, names []string) []string {
	var violations []string
	guard := appVar + ".Err()"
	reported := make(map[int]bool)

	for use := populateAt + 1; use < end && use < len(code); use++ {
		if !referencesAny(code[use], names) {
			continue
		}
		scope := enclosingClosure(code, populateAt, use)
		if reported[scope] {
			continue
		}
		if hasGuardBefore(code, populateAt, use, scope, guard) {
			continue
		}
		reported[scope] = true
		violations = append(violations,
			fmt.Sprintf("%s:%d: %s", file, use+1, strings.TrimSpace(lines[use])))
	}

	return violations
}

// hasGuardBefore は、use 行より前にあり、かつ use を必ず先行実行するガードが存在するかを返します。
//
// ガードが関数直下（囲む関数リテラルなし）にあれば、後続のどのクロージャの参照も先行実行されます。
// クロージャの中にあるガードは、同じクロージャ内の参照しかカバーしません（別のクロージャは独立に
// 呼ばれうるため）。入れ子は最も内側のクロージャだけで判定するので、多重入れ子では
// カバーしていても違反とみなす側（保守的）に倒れます。
func hasGuardBefore(code []string, populateAt, use, useScope int, guard string) bool {
	for g := populateAt + 1; g < use; g++ {
		if !strings.Contains(code[g], guard) {
			continue
		}
		guardScope := enclosingClosure(code, populateAt, g)
		if guardScope == -1 || guardScope == useScope {
			return true
		}
	}
	return false
}

func Test_collectUnguardedFxPopulate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照より前にErr検査があれば違反にしない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar a A\n\tapp := fx.New(fx.Populate(&a))\n" +
				"\tif err := app.Err(); err != nil {\n\t\treturn err\n\t}\n\treturn a.Do()\n}\n"
			sites, analyzed, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Equal(t, 1, sites)
			assert.Equal(t, 1, analyzed)
			assert.Empty(t, violations)
		})

		t.Run("populate対象を一度も参照しなければ検査の有無を問わない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() *fx.App {\n\tvar a A\n\tapp := fx.New(fx.Populate(&a))\n\treturn app\n}\n"
			_, analyzed, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Equal(t, 1, analyzed)
			assert.Empty(t, violations)
		})

		t.Run("引数を複数行に分けた呼び出しも解析できる", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar (\n\t\ta A\n\t\tb B\n\t)\n" +
				"\tapp := fx.New(\n\t\tfx.Populate(\n\t\t\t&a,\n\t\t\t&b,\n\t\t),\n\t)\n" +
				"\tif err := app.Err(); err != nil {\n\t\treturn err\n\t}\n\treturn a.Do(b)\n}\n"
			_, analyzed, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Equal(t, 1, analyzed)
			assert.Empty(t, violations)
		})

		t.Run("クロージャごとに検査していれば違反にしない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() (func() error, func() error) {\n\tvar logger L\n" +
				"\tapp := fx.New(fx.Populate(&logger))\n\n" +
				"\tstart := func() error {\n\t\tif err := app.Err(); err != nil {\n\t\t\treturn err\n\t\t}\n" +
				"\t\treturn logger.Do()\n\t}\n\n" +
				"\tstop := func() error {\n\t\tif err := app.Err(); err != nil {\n\t\t\treturn err\n\t\t}\n" +
				"\t\treturn logger.Close()\n\t}\n\n\treturn start, stop\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Empty(t, violations)
		})

		t.Run("関数直下の検査は後続のクロージャもカバーする", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() func() error {\n\tvar logger L\n" +
				"\tapp := fx.New(fx.Populate(&logger))\n" +
				"\tif err := app.Err(); err != nil {\n\t\treturn nil\n\t}\n\n" +
				"\treturn func() error {\n\t\treturn logger.Do()\n\t}\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Empty(t, violations)
		})

		t.Run("対象を特定できない包み方は解析対象から外す", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() {\n\tvar got []T\n" +
				"\tapp := fx.New(fx.Populate(fx.Annotate(&got, fx.ParamTags(\"g\"))))\n\tuse(app, got)\n}\n"
			sites, analyzed, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Equal(t, 1, sites)
			assert.Zero(t, analyzed)
			assert.Empty(t, violations)
		})

		t.Run("fx.Newを変数で受けていない呼び出しは解析対象から外す", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() *fx.App {\n\tvar a A\n\treturn fx.New(fx.Populate(&a))\n}\n"
			sites, analyzed, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Equal(t, 1, sites)
			assert.Zero(t, analyzed)
			assert.Empty(t, violations)
		})

		t.Run("対象名を字面で含むコメントは参照とみなさない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar logger L\n\tapp := fx.New(fx.Populate(&logger))\n" +
				"\tsetup() // logger を触る前に構築エラーを返す\n\t/* logger */\n" +
				"\tif err := app.Err(); err != nil {\n\t\treturn err\n\t}\n" +
				"\treturn logger.Do()\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Empty(t, violations)
		})

		t.Run("対象名を部分文字列として含む別の識別子は参照とみなさない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar logger L\n\tapp := fx.New(fx.Populate(&logger))\n" +
				"\tloggerFactory.Warm()\n\tif err := app.Err(); err != nil {\n\t\treturn err\n\t}\n" +
				"\treturn logger.Do()\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Empty(t, violations)
		})

		t.Run("fx.Populateを含まないソースは呼び出し0件で違反なし", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\treturn nil\n}\n"
			sites, analyzed, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			assert.Zero(t, sites)
			assert.Zero(t, analyzed)
			assert.Empty(t, violations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Err検査が無いまま参照していると検出する", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar a A\n\tapp := fx.New(fx.Populate(&a))\n" +
				"\tif err := app.Start(); err != nil {\n\t\treturn err\n\t}\n\treturn a.Do()\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:9: return a.Do()", violations[0])
		})

		t.Run("Err検査が参照より後ろにあると検出する", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar a A\n\tapp := fx.New(fx.Populate(&a))\n" +
				"\ta.Warm()\n\tif err := app.Err(); err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:6: a.Warm()", violations[0])
		})

		t.Run("別レシーバのErr呼び出しはガードとみなさない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar logger L\n\tapp := fx.New(fx.Populate(&logger))\n" +
				"\tif err := resp.Err(); err != nil {\n\t\treturn err\n\t}\n\treturn logger.Do()\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:9: return logger.Do()", violations[0])
		})

		t.Run("片方のクロージャだけ検査していると他方を検出する", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() (func() error, func() error) {\n\tvar logger L\n" +
				"\tapp := fx.New(fx.Populate(&logger))\n\n" +
				"\tstart := func() error {\n\t\tif err := app.Err(); err != nil {\n\t\t\treturn err\n\t\t}\n" +
				"\t\treturn logger.Do()\n\t}\n\n" +
				"\tstop := func() error {\n\t\treturn logger.Close()\n\t}\n\n\treturn start, stop\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:15: return logger.Close()", violations[0])
		})

		t.Run("raw string内の行頭閉じ波括弧で走査を打ち切らない", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar logger L\n\tapp := fx.New(fx.Populate(&logger))\n" +
				"\tconst tmpl = `\n}\n`\n\t_ = app\n\treturn logger.Do()\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:10: return logger.Do()", violations[0])
		})

		t.Run("複数対象のうち一つでも検査前に参照していると検出する", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar (\n\t\ta A\n\t\tb B\n\t)\n" +
				"\tapp := fx.New(fx.Populate(&a, &b))\n\tb.Warm()\n" +
				"\tif err := app.Err(); err != nil {\n\t\treturn err\n\t}\n\treturn a.Do()\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:9: b.Warm()", violations[0])
		})

		t.Run("同じクロージャ内の複数参照は最初の1件だけ報告する", func(t *testing.T) {
			t.Parallel()
			src := "package p\n\nfunc f() error {\n\tvar a A\n\tapp := fx.New(fx.Populate(&a))\n" +
				"\ta.Warm()\n\ta.Do()\n\t_ = app\n\treturn nil\n}\n"
			_, _, violations := collectUnguardedFxPopulate(strings.Split(src, "\n"), "p.go")
			require.Len(t, violations, 1)
			assert.Equal(t, "p.go:6: a.Warm()", violations[0])
		})
	})
}

func Test_unguardedUses(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ガード済みなら空を返す", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split("x\n\tfx.Populate(&a)\n\tif err := app.Err(); err != nil {\n\t}\n\ta.Do()\n}", "\n")
			assert.Empty(t, unguardedUses(lines, lines, "p.go", 1, 5, "app", []string{"a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ガードが無ければ参照行を返す", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split("x\n\tfx.Populate(&a)\n\ta.Do()\n}", "\n")
			assert.Equal(t, []string{"p.go:3: a.Do()"}, unguardedUses(lines, lines, "p.go", 1, 3, "app", []string{"a"}))
		})
	})
}

func Test_hasGuardBefore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同一スコープのガードを認める", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split("x\n\tapp := fx.New()\n\tif err := app.Err(); err != nil {\n\t}\n\ta.Do()", "\n")
			assert.True(t, hasGuardBefore(lines, 1, 4, -1, "app.Err()"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別クロージャ内のガードは認めない", func(t *testing.T) {
			t.Parallel()
			src := "x\n\tapp := fx.New()\n\tstart := func() error {\n\t\tif err := app.Err(); err != nil {\n\t\t}\n\t}\n" +
				"\tstop := func() error {\n\t\ta.Do()\n\t}"
			lines := strings.Split(src, "\n")
			assert.False(t, hasGuardBefore(lines, 1, 7, 6, "app.Err()"))
		})

		t.Run("ガードが無ければ偽", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split("x\n\tapp := fx.New()\n\ta.Do()", "\n")
			assert.False(t, hasGuardBefore(lines, 1, 2, -1, "app.Err()"))
		})
	})
}

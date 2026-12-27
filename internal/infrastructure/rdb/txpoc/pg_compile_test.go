package txpoc_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const pgNegatives = "testdata/pgneg"

var (
	pgBuildDir = flag.String("txpoc.pg-build-dir", "", "directory holding the build and type check results of the negatives")
	wantRule   = regexp.MustCompile(`// want (.+)`)
	wantBuild  = regexp.MustCompile(`// want ([\w-]+):(\d+) "(.+)"`)
	diagnostic = regexp.MustCompile(`([\w./-]+\.go):(\d+):(\d+): (.*)`)
)

type (
	checkResult struct {
		Passed     bool             `json:"passed"`
		Files      int              `json:"files"`
		ScopeError string           `json:"scopeError"`
		Violations []checkViolation `json:"violations"`
	}

	checkViolation struct {
		File string `json:"file"`
		Line int    `json:"line"`
		Rule string `json:"rule"`
	}

	buildEvent struct {
		ImportPath string `json:"ImportPath"` //nolint:tagliatelle // go build -json の項目名
		Action     string `json:"Action"`     //nolint:tagliatelle // go build -json の項目名
		Output     string `json:"Output"`     //nolint:tagliatelle // go build -json の項目名
	}

	buildDiagnostic struct {
		path, column, message string
		line                  int
	}
)

// negativeResult は、make の手順が書いた name の中身を返します。その置き場所が無い実行では、試験を飛ばします。
func negativeResult(t *testing.T, name string) []byte {
	t.Helper()
	if *pgBuildDir == "" {
		t.Skip("負例をビルドした結果の置き場所が、この実行には渡されていない")
	}
	b, err := pkgfs.OS{}.ReadFile(filepath.Join(*pgBuildDir, name))
	require.NoError(t, err)
	return b
}

func readCheck(t *testing.T, name string) checkResult {
	t.Helper()
	var res checkResult
	require.NoError(t, json.Unmarshal(negativeResult(t, name), &res))
	return res
}

// wantedRules は、path の「// want 規則」を「行:規則」に並べます。
func wantedRules(t *testing.T, path string) []string {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile(path)
	require.NoError(t, err)
	var out []string
	for i, line := range strings.Split(string(b), "\n") {
		if m := wantRule.FindStringSubmatch(line); m != nil {
			for rule := range strings.FieldsSeq(m[1]) {
				out = append(out, strconv.Itoa(i+1)+":"+rule)
			}
		}
	}
	slices.Sort(out)
	return out
}

func recordNone(t *testing.T, id string, observed map[string]any) {
	t.Helper()
	recordPg(t, id, pgverify.Record{Reached: true, Form: "none", Observed: observed})
}

// recordRules は、型の検査が file に付けた違反を、file に書いた期待と比べて残します。
// 型の検査は、ビルドできたパッケージだけを読むので、範囲のエラーが無いことがビルドの成功を表します。
func recordRules(t *testing.T, id, file string) {
	t.Helper()
	res := readCheck(t, "check.json")
	require.Empty(t, res.ScopeError)
	var got []string
	for _, v := range res.Violations {
		if v.File == file {
			got = append(got, strconv.Itoa(v.Line)+":"+v.Rule)
		}
	}
	slices.Sort(got)
	want := wantedRules(t, filepath.Join(pgNegatives, "check", file))
	assert.Equal(t, want, got)
	observed := map[string]any{"buildSucceeded": true, "checkPassed": len(got) == 0}
	if len(want) > 0 {
		observed["violationsMatch"] = slices.Equal(want, got)
	}
	recordNone(t, id, observed)
}

// recordScope は、調べる範囲が欠けた検査が、違反ではなく reason のエラーで終わったことを残します。
func recordScope(t *testing.T, id, name, reason string) {
	t.Helper()
	res := readCheck(t, name)
	require.Contains(t, res.ScopeError, reason)
	recordNone(t, id, map[string]any{"checkPassed": res.Passed, "failedAsScope": res.ScopeError != "" && len(res.Violations) == 0})
}

// readBuild は、pkg のビルドが失敗したかと、その診断を返します。
func readBuild(t *testing.T, name, pkg string) (bool, []buildDiagnostic) {
	t.Helper()
	var failed bool
	var out []buildDiagnostic
	dec := json.NewDecoder(bytes.NewReader(negativeResult(t, name)))
	for dec.More() {
		var e buildEvent
		require.NoError(t, dec.Decode(&e))
		if !strings.HasSuffix(e.ImportPath, "/"+pgNegatives+"/"+pkg) {
			continue
		}
		failed = failed || e.Action == "build-fail"
		if m := diagnostic.FindStringSubmatch(e.Output); m != nil {
			line, err := strconv.Atoi(m[2])
			require.NoError(t, err)
			out = append(out, buildDiagnostic{path: m[1], line: line, column: m[3], message: m[4]})
		}
	}
	return failed, out
}

func diagnosticKind(message string) string {
	switch {
	case strings.HasPrefix(message, "cannot use "):
		return "type-mismatch"
	case strings.Contains(message, " undefined "):
		return "undefined"
	default:
		return "other"
	}
}

// recordBuildError は、pkg の f.go が、「// want 種類:列 "診断の一部"」を書いた行のその列だけで、その理由で止まったことを残します。
func recordBuildError(t *testing.T, id, name, pkg string) {
	t.Helper()
	failed, diagnostics := readBuild(t, name, pkg)
	require.Len(t, diagnostics, 1)
	got := diagnostics[0]
	file := filepath.Join(pgNegatives, pkg, "f.go")
	b, err := pkgfs.OS{}.ReadFile(file)
	require.NoError(t, err)
	lines := strings.Split(string(b), "\n")
	require.LessOrEqual(t, got.line, len(lines))
	want := wantBuild.FindStringSubmatch(lines[got.line-1])
	matched := want != nil && strings.HasSuffix(got.path, file) &&
		want[1] == diagnosticKind(got.message) && want[2] == got.column && strings.Contains(got.message, want[3])
	recordNone(t, id, map[string]any{
		"buildSucceeded": !failed, "diagnosticAtMarkedLine": matched, "diagnostic": diagnosticKind(got.message),
	})
}

// recordControl は、pkg をビルドした成果物があることを残します。失敗の記録が無いだけでは、成功とみなしません。
func recordControl(t *testing.T, id, pkg string) {
	t.Helper()
	built := false
	for line := range strings.Lines(string(negativeResult(t, "controls.txt"))) {
		path, export, _ := strings.Cut(strings.TrimSpace(line), " ")
		built = built || (strings.HasSuffix(path, "/"+pgNegatives+"/"+pkg) && export != "")
	}
	recordNone(t, id, map[string]any{"buildSucceeded": built})
}

func TestPgPoCCompileError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正しい型の呼び出しは、ビルドできる", func(t *testing.T) {
			t.Parallel()
			recordControl(t, "PG-N01/control", "n01/control")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Eq に別の型の値を渡すと、その行でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			recordBuildError(t, "PG-N01/eq", "build.json", "n01/eq")
		})

		t.Run("Value に別の型の値を渡すと、その行でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			recordBuildError(t, "PG-N01/value", "build.json", "n01/value")
		})

		t.Run("UUID の列に decimal を渡すと、その行でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			recordBuildError(t, "PG-N01/uuid-decimal", "build.json", "n01/uuiddecimal")
		})
	})
}

func TestPgPoCDroppedColumn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列があれば、その列を使う呼び出しをビルドできる", func(t *testing.T) {
			t.Parallel()
			recordControl(t, "PG-N02/control", "n02")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列を落として生成し直すと、その列を使う行でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			recordBuildError(t, "PG-N02/dropped-column", "build-dropped.json", "n02")
		})
	})
}

func TestPgPoCTypecheck(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実際に使う DAO の 2 つのファイルには、違反が無い", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "dao-files.json")
			require.Empty(t, res.ScopeError)
			assert.Empty(t, res.Violations)
			recordNone(t, "PG-N04/dao-files", map[string]any{
				"buildSucceeded": true, "checkPassed": res.Passed, "violations": len(res.Violations), "inspectedFiles": res.Files,
			})
		})

		t.Run("見本の全体で、違反は「// want」と過不足なく一致する", func(t *testing.T) {
			t.Parallel()
			res := readCheck(t, "check.json")
			files, err := pkgfs.OS{}.Glob(filepath.Join(pgNegatives, "check", "*.go"))
			require.NoError(t, err)
			require.Len(t, files, res.Files)
			var want []string
			got := make([]string, 0, len(res.Violations))
			for _, file := range files {
				for _, rule := range wantedRules(t, file) {
					want = append(want, filepath.Base(file)+":"+rule)
				}
			}
			for _, v := range res.Violations {
				got = append(got, v.File+":"+strconv.Itoa(v.Line)+":"+v.Rule)
			}
			assert.ElementsMatch(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Update に別の型の値を渡すと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/update-any", "n04_update_any.go")
		})

		t.Run("型の違う列同士を比べると違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/compare-columns", "n04_compare_columns.go")
		})

		t.Run("型の違う列を SetCol に渡すと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/set-column", "n04_set_column.go")
		})

		t.Run("衝突時の更新に別の型の値を渡すと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/on-conflict-value", "n04_on_conflict_value.go")
		})

		t.Run("メソッドを変数に入れて呼ぶと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/method-variable", "n04_method_variable.go")
		})

		t.Run("列を変数に入れて比べると違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/column-variable", "n04_column_variable.go")
		})

		t.Run("更新する列が無いと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/zero-columns", "n04_zero_columns.go")
		})

		t.Run("DAO の列に別の列を代入すると違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/column-reassigned", "n04_column_reassigned.go")
		})

		t.Run("DO を別の表のものに差し替えると違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/dao-replaced", "n04_dao_replaced.go")
		})

		t.Run("独自のインターフェースに入れて呼ぶと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/interface-call", "n04_interface_call.go")
		})

		t.Run("列を補助の関数に渡すと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/helper-function", "n04_helper_function.go")
		})

		t.Run("別の表の列を更新に使うと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/update-other-table", "n04_update_other_table.go")
		})

		t.Run("別の表の列の値を衝突時の更新に使うと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/on-conflict-other-table", "n04_on_conflict_other_table.go")
		})

		t.Run("UpdateAll を使うと違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/on-conflict-form", "n04_on_conflict_form.go")
		})

		t.Run("date の列に NOW() を入れると違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/expression-type", "n04_expression_type.go")
		})

		t.Run("型の無い nil を入れると違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/untyped-nil", "n04_untyped_nil.go")
		})

		t.Run("引数の無い NotIn を違反にする", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N04/empty-not-in", "n04_empty_not_in.go")
		})

		t.Run("DAO の操作が無いファイルがあれば、合格にしない", func(t *testing.T) {
			t.Parallel()
			recordScope(t, "PG-N04/scope/no-operation", "no-operation.json", "a checked file has no DAO operation")
		})

		t.Run("ビルドの条件で外れたファイルがあれば、合格にしない", func(t *testing.T) {
			t.Parallel()
			recordScope(t, "PG-N04/scope/missing-file", "missing-file.json", "a checked file must appear exactly once")
		})

		t.Run("対象でないファイルが DAO を使っていれば、合格にしない", func(t *testing.T) {
			t.Parallel()
			recordScope(t, "PG-N04/scope/other-file", "other-file.json", "a file outside the check uses the DAO")
		})

		t.Run("type タグの無い列があれば、合格にしない", func(t *testing.T) {
			t.Parallel()
			recordScope(t, "PG-N04/scope/untagged-column", "untagged-column.json", "a model field has no column or type tag")
		})

		t.Run("型の情報が欠けていれば、合格にしない", func(t *testing.T) {
			t.Parallel()
			recordScope(t, "PG-N04/scope/load-error", "load-error.json", "no export data")
		})
	})
}

func TestPgPoCTypecheckMisses(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("常に真になる条件は、見逃す", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N06/always-true", "n06_always_true.go")
		})

		t.Run("型の同じ別の列との比較は、見逃す", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N06/same-type-column", "n06_same_type_column.go")
		})

		t.Run("更新する列の書き忘れは、見逃す", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N06/partial-update", "n06_partial_update.go")
		})

		t.Run("空のスライスを展開した NotIn は、見逃す", func(t *testing.T) {
			t.Parallel()
			recordRules(t, "PG-N06/empty-slice-not-in", "n06_empty_slice_not_in.go")
		})
	})
}

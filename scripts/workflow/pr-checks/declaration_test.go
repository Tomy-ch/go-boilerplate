package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const alwaysA = `{"name": "a", "workflow": "a.yaml", "always": "x"}`

func declare(checks ...string) string {
	return `{"checks": [` + strings.Join(checks, ", ") + `]}`
}

func mustParse(t *testing.T, checks ...string) *declarations {
	t.Helper()
	decls, err := parseDeclarations(declare(checks...))
	require.NoError(t, err)
	return decls
}

func Test_parseDeclarations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3 種類の条件を宣言順に読む", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t,
				`{"name": "z", "workflow": "z.yaml", "paths": [".github/workflows/z.yaml", "**.go"]}`,
				`{"name": "b", "workflow": "b.yml", "branches": ["develop", "production"]}`,
				`{"name": "c", "workflow": "c.yaml", "always": "every # change matters"}`,
			)
			assert.Equal(t, []string{"z.yaml", "b.yml", "c.yaml"}, decls.names)
			assert.Equal(t, []string{".github/workflows/z.yaml", "**.go"}, decls.checks["z.yaml"].paths)
			assert.Equal(t, []string{"develop", "production"}, decls.checks["b.yml"].branches)
			assert.Equal(t, "every # change matters", decls.checks["c.yaml"].always)
		})

		t.Run("pathsReason を書いても、起動の条件は変わらない", func(t *testing.T) {
			t.Parallel()
			withReason := `{"name": "a", "workflow": "a.yaml", "pathsReason": "理由", "paths": ["**.go"]}`
			got, err := parseDeclarations(declare(withReason))
			require.NoError(t, err)
			assert.Equal(t, mustParse(t, `{"name": "a", "workflow": "a.yaml", "paths": ["**.go"]}`), got)
		})

		t.Run("値が null のキーは、書いていないのと同じに読む", func(t *testing.T) {
			t.Parallel()
			withNull := `{"name": "a", "workflow": "a.yaml", "always": "x", "paths": null, "branches": null, "removable": null, "skipUnfilteredRun": null}`
			got, err := parseDeclarations(declare(withNull))
			require.NoError(t, err)
			assert.Equal(t, mustParse(t, alwaysA), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の無い宣言を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare())
			require.ErrorIs(t, err, errSyntax)
			_, err = parseDeclarations("{}")
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("空のファイルと途中で切れた宣言を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations("")
			require.ErrorIs(t, err, errSyntax)
			_, err = parseDeclarations(`{"checks": [` + alwaysA)
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("宣言の後ろの余分な値を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(alwaysA) + "{}")
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("知らないキーを名指しして弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(`{"name": "a", "workflow": "a.yaml", "always": "x", "types": ["edited"]}`))
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "types")
		})

		t.Run("大文字と小文字の違うキーを弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(`{"name": "a", "workflow": "a.yaml", "always": "x", "Removable": "y"}`))
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("同じキーの 2 つ目で上書きせずに弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(`{"name": "a", "workflow": "a.yaml", "paths": ["a"], "paths": ["b"]}`))
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("配列でない paths を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(`{"name": "a", "workflow": "a.yaml", "paths": "a"}`))
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("空の配列の paths と branches を、always があっても弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(`{"name": "a", "workflow": "a.yaml", "always": "x", "paths": []}`))
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "paths")
			_, err = parseDeclarations(declare(`{"name": "a", "workflow": "a.yaml", "always": "x", "branches": []}`))
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "branches")
		})

		t.Run("同じ workflow の検査が 2 つあれば弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(alwaysA, `{"name": "b", "workflow": "a.yaml", "always": "x"}`))
			require.ErrorIs(t, err, errDuplicate)
			assert.Contains(t, err.Error(), "workflow a.yaml")
		})

		t.Run("同じ name の検査が 2 つあれば弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(alwaysA, `{"name": "a", "workflow": "b.yaml", "always": "x"}`))
			require.ErrorIs(t, err, errDuplicate)
			assert.Contains(t, err.Error(), "name a")
		})

		t.Run("読めない検査を、何件目かと workflow を添えて弾く", func(t *testing.T) {
			t.Parallel()
			_, err := parseDeclarations(declare(alwaysA, `{"name": "", "workflow": "b.yaml", "always": "x"}`))
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), `2 件目の検査 "b.yaml"`)
		})
	})
}

func Test_declaredCheck_read(t *testing.T) {
	t.Parallel()

	reason := "理由"
	skipReason := "外す理由"
	blank := " "

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーごとの欄へ載せる", func(t *testing.T) {
			t.Parallel()
			got, err := declaredCheck{
				Name: "検査", Workflow: "a.yaml", Paths: []string{"a"}, Branches: []string{"b"}, Removable: &reason,
				AbsentPaths: map[string]string{"a": reason}, SkippableJobs: map[string]string{"scan": reason},
				SkipUnfilteredRun: &skipReason,
			}.read()
			require.NoError(t, err)
			assert.Equal(t, &prCheck{
				name: "検査", paths: []string{"a"}, branches: []string{"b"}, removable: "理由",
				absentPaths: map[string]string{"a": "理由"}, skippableJobs: map[string]string{"scan": "理由"},
				skipUnfilteredRun: "外す理由",
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow のファイル名でない値を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{Name: "a", Workflow: "a.toml", Always: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
			_, err = declaredCheck{Name: "a", Workflow: "../a.yaml", Always: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
			_, err = declaredCheck{Name: "a", Always: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("空の name を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{Name: blank, Workflow: "a.yaml", Always: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "name")
		})

		t.Run("理由の無い always と removable と skipUnfilteredRun を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{Name: "a", Workflow: "a.yaml", Always: &blank}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "always")
			_, err = declaredCheck{Name: "a", Workflow: "a.yaml", Always: &reason, Removable: &blank}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "removable")
			_, err = declaredCheck{Name: "a", Workflow: "a.yaml", Always: &reason, SkipUnfilteredRun: &blank}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "skipUnfilteredRun")
		})

		t.Run("理由の無い pathsReason を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{Name: "a", Workflow: "a.yaml", Paths: []string{"a"}, PathsReason: &blank}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "pathsReason")
		})

		t.Run("paths の無い検査の pathsReason を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{Name: "a", Workflow: "a.yaml", Always: &reason, PathsReason: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "pathsReason")
		})

		t.Run("空の paths と branches を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{Name: "a", Workflow: "a.yaml", Paths: []string{}, Always: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "paths")
			_, err = declaredCheck{Name: "a", Workflow: "a.yaml", Branches: []string{}, Always: &reason}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "branches")
		})

		t.Run("理由の無い absentPaths と skippableJobs を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{
				Name: "a", Workflow: "a.yaml", Paths: []string{"a"}, AbsentPaths: map[string]string{"a": blank},
			}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "absentPaths")
			_, err = declaredCheck{Name: "a", Workflow: "a.yaml", Always: &reason, SkippableJobs: map[string]string{"scan": blank}}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "skippableJobs")
		})

		t.Run("paths に無い absentPaths を名指しで弾く", func(t *testing.T) {
			t.Parallel()
			_, err := declaredCheck{
				Name: "a", Workflow: "a.yaml", Paths: []string{"a"}, AbsentPaths: map[string]string{"b.txt": reason},
			}.read()
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "b.txt")
		})
	})
}

func Test_readReason(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた理由を返し、キーが無ければ空にする", func(t *testing.T) {
			t.Parallel()
			value := "撤去の対象"
			got, err := readReason("removable", &value)
			require.NoError(t, err)
			assert.Equal(t, "撤去の対象", got)
			got, err = readReason("removable", nil)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の理由をキーの名前つきで弾く", func(t *testing.T) {
			t.Parallel()
			value := ""
			_, err := readReason("removable", &value)
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "removable")
		})
	})
}

func Test_inspectReasons(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無いときと、すべてに理由があるときは通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, inspectReasons("absentPaths", nil))
			require.NoError(t, inspectReasons("absentPaths", map[string]string{"a": "理由", "b": "理由"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の一覧をキーの名前つきで弾く", func(t *testing.T) {
			t.Parallel()
			err := inspectReasons("absentPaths", map[string]string{})
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), "absentPaths")
		})

		t.Run("理由の無い項目を名指しで弾く", func(t *testing.T) {
			t.Parallel()
			err := inspectReasons("skippableJobs", map[string]string{"a": "理由", "scan": " "})
			require.ErrorIs(t, err, errSyntax)
			assert.Contains(t, err.Error(), `"scan"`)
		})
	})
}

func Test_inspectList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーの無い一覧と、重複の無い一覧を通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, inspectList("paths", nil))
			assert.NoError(t, inspectList("paths", []string{"b", "a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の一覧を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, inspectList("paths", []string{}), errSyntax)
		})

		t.Run("同じ値の重複を、キーと値を添えて弾く", func(t *testing.T) {
			t.Parallel()
			err := inspectList("paths", []string{"a", "b", "a"})
			require.ErrorIs(t, err, errDuplicate)
			assert.Contains(t, err.Error(), "paths の a")
		})
	})
}

func Test_declarations_inspectPaths(t *testing.T) {
	t.Parallel()

	root := fstest.MapFS{"docs/a.md": {}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在する path と、理由のある path と、paths の無い検査を通す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, alwaysA,
				`{"name": "b", "workflow": "b.yaml", "paths": ["docs/**", "gone/**"], "absentPaths": {"gone/**": "追跡しない"}}`)
			assert.Empty(t, decls.inspectPaths(root))
		})

		t.Run("実在するようになった path に理由が残っていても通す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, `{"name": "b", "workflow": "b.yaml", "paths": ["docs/**"], "absentPaths": {"docs/**": "追跡しない"}}`)
			assert.Empty(t, decls.inspectPaths(root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在しない path を、検査の名前と直し方を添えて 1 件ずつ返す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, `{"name": "b", "workflow": "b.yaml", "paths": ["gone.txt", "docs/a.md", "gone/**"]}`)
			problems := decls.inspectPaths(root)
			require.Len(t, problems, 2)
			require.ErrorIs(t, problems[0], errPathGone)
			assert.Contains(t, problems[0].Error(), "b.yaml: gone.txt")
			assert.Contains(t, problems[0].Error(), "absentPaths")
			assert.Contains(t, problems[1].Error(), "b.yaml: gone/**")
		})
	})
}

func Test_missingFrom(t *testing.T) {
	t.Parallel()

	root := fstest.MapFS{"docs/a.md": {}, "docs/adr/b.md": {}, "go.mod": {}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記号の無い path は、その名前のファイルがあれば認める", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, missingFrom(root, "docs/a.md"))
			assert.Empty(t, missingFrom(root, "go.mod"))
		})

		t.Run("パターンは、最初の記号より前のディレクトリがあれば認める", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, missingFrom(root, "docs/**"))
			assert.Empty(t, missingFrom(root, "docs/adr/00*.md"))
			assert.Empty(t, missingFrom(root, "docs/[ab].md"))
			assert.Empty(t, missingFrom(root, "docs/a?.md"))
			assert.Empty(t, missingFrom(root, "docs/a+.md"))
		})

		t.Run("ディレクトリの無いパターンは確かめられないので、認める", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, missingFrom(root, "**.go"))
			assert.Empty(t, missingFrom(root, "gone*"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いファイルと、ファイルでなくディレクトリを指す path を認めない", func(t *testing.T) {
			t.Parallel()
			assert.NotEmpty(t, missingFrom(root, "docs/gone.md"))
			assert.NotEmpty(t, missingFrom(root, "docs"))
			assert.NotEmpty(t, missingFrom(root, "/go.mod"))
		})

		t.Run("無いディレクトリと、ファイルの下から始まるパターンを認めない", func(t *testing.T) {
			t.Parallel()
			assert.NotEmpty(t, missingFrom(root, "doc/**"))
			assert.Contains(t, missingFrom(root, "docs/gone/*.md"), "docs/gone")
			assert.NotEmpty(t, missingFrom(root, "go.mod/**"))
		})
	})
}

func Test_declarations_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件のそろった宣言を通す", func(t *testing.T) {
			t.Parallel()
			decls := &declarations{names: []string{"a.yaml"}, checks: map[string]*prCheck{"a.yaml": {always: "x"}}}
			assert.NoError(t, decls.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の無い宣言を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&declarations{}).validate(), errSyntax)
		})

		t.Run("不正な検査を名指しする", func(t *testing.T) {
			t.Parallel()
			decls := &declarations{
				names:  []string{"a.yaml", "b.yaml"},
				checks: map[string]*prCheck{"a.yaml": {always: "x"}, "b.yaml": {}},
			}
			err := decls.validate()
			require.ErrorIs(t, err, errCondition)
			assert.Contains(t, err.Error(), "b.yaml")
			assert.NotContains(t, err.Error(), "a.yaml")
		})
	})
}

func Test_prCheck_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("paths を照合できる形にする", func(t *testing.T) {
			t.Parallel()
			c := &prCheck{paths: []string{"docs/**"}, branches: []string{"develop"}}
			require.NoError(t, c.validate())
			assert.True(t, c.watched.matches("docs/a.md"))
			assert.False(t, c.watched.matches("go.mod"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件の無い検査を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{}).validate(), errCondition)
		})

		t.Run("always と絞り込みの併記を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{always: "x", paths: []string{"a"}}).validate(), errCondition)
			require.ErrorIs(t, (&prCheck{always: "x", branches: []string{"a"}}).validate(), errCondition)
		})

		t.Run("解釈できない paths と branches を弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&prCheck{paths: []string{"!a"}}).validate(), errPattern)
			require.ErrorIs(t, (&prCheck{branches: []string{"!a"}}).validate(), errPattern)
		})
	})
}

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

// fixtureOptions は、fixture の name を調べる引数の値です。
func fixtureOptions(t *testing.T, name string) options {
	t.Helper()
	dir := t.TempDir()
	list, err := os.Create(filepath.Join(dir, "list.json")) //nolint:gosec // テストの一時ファイル
	require.NoError(t, err)
	defer func() { require.NoError(t, list.Close()) }()
	enc := json.NewEncoder(list)
	for _, l := range fixtureList(t) {
		require.NoError(t, enc.Encode(l))
	}
	imports := filepath.Join(dir, "imports.json")
	writeFile(t, imports, `{"ImportPath":"`+fixtureRoot+name+`"}`)
	return options{
		list: list.Name(), imports: imports, target: fixtureRoot + name, query: queryPath,
		out: filepath.Join(dir, "out.json"), files: []string{name + ".go"},
	}
}

func arguments(o options) []string {
	return []string{
		"-list", o.list, "-imports", o.imports, "-target", o.target, "-query", o.query, "-out", o.out,
		"-files", strings.Join(o.files, ","),
	}
}

func productArguments(o options) []string {
	return []string{"-all", "-rdb", o.rdb, "-schema", o.schema, "-skip", strings.Join(o.skip, ",")}
}

func readResult(t *testing.T, path string) result {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // テストが書いた一時ファイル
	require.NoError(t, err)
	var res result
	require.NoError(t, json.Unmarshal(b, &res))
	return res
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反が無ければ、合格の結果を書いて 0 を返す", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "good")
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 0, run(arguments(o), &stdout, &stderr))
			assert.Equal(t, result{Target: o.target, Passed: true, Files: 1, Violations: []violation{}}, readResult(t, o.out))
			assert.Empty(t, stdout.String()+stderr.String())
		})

		t.Run("製品の検査なら、調べた数を出して 0 を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			o.skip = append(o.skip, fixtureRoot+"product/bad")
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 0, run(append(arguments(o), productArguments(o)...), &stdout, &stderr))
			assert.Equal(t, "DAO の書き方: 違反なし（3 ファイル、操作 5）\n", stdout.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反があれば、場所と規則を出して 1 を返す", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "bad")
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 1, run(arguments(o), &stdout, &stderr))
			first, _, _ := strings.Cut(stdout.String(), "\n")
			assert.Equal(t, "bad.go:21: position: DAO の値を、許した位置の外で使っている: field.Expr", first)
			res := readResult(t, o.out)
			assert.False(t, res.Passed)
			assert.Len(t, res.Violations, strings.Count(stdout.String(), "\n"))
		})

		t.Run("調べられなければ、理由を書いて 2 を返す", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "idle")
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 2, run(arguments(o), &stdout, &stderr))
			assert.Contains(t, stderr.String(), errNoOperation.Error())
			assert.Contains(t, readResult(t, o.out).ScopeError, errNoOperation.Error())
		})

		t.Run("製品の検査で違反があれば、パッケージからの場所を出して 1 を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 1, run(append(arguments(o), productArguments(o)...), &stdout, &stderr))
			assert.True(t, strings.HasPrefix(stdout.String(), fixtureRoot+"product/bad/bad.go:"))
		})

		t.Run("引数が誤っているか、結果を書けなければ 2 を返す", func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 2, run([]string{"-unknown"}, &stdout, &stderr))
			assert.Equal(t, 2, run(nil, &stdout, &stderr))
		})
	})
}

func Test_parseOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルの名前をカンマで分け、空を捨てる", func(t *testing.T) {
			t.Parallel()
			o, err := parseOptions([]string{"-files", "a.go,,b.go", "-target", "t", "-all", "-skip", "p,q", "-allow-empty"}, &bytes.Buffer{})
			require.NoError(t, err)
			assert.Equal(t, options{target: "t", files: []string{"a.go", "b.go"}, skip: []string{"p", "q"}, all: true, allowEmpty: true}, o)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない引数なら失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := parseOptions([]string{"-unknown"}, &bytes.Buffer{})
			require.ErrorContains(t, err, "failed to parse flags")
		})
	})
}

func Test_inspect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("調べたファイルの数と違反を返す", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "good")
			assert.Equal(t, result{Target: o.target, Passed: true, Files: 1, Violations: []violation{}}, inspect(o))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("製品の検査で、一覧か schema を読めなければ、合格にせず理由を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			o.schema = "none"
			res := inspect(o)
			assert.False(t, res.Passed)
			assert.Contains(t, res.ScopeError, "failed to read schema")
			assert.Contains(t, inspect(options{all: true}).ScopeError, "failed to open package list")
		})

		t.Run("調べられなければ、合格にせず理由を返す", func(t *testing.T) {
			t.Parallel()
			res := inspect(options{})
			assert.False(t, res.Passed)
			assert.NotEmpty(t, res.ScopeError)
		})
	})
}

func Test_check(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("import の一覧を省いても調べる", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "good")
			o.imports = ""
			got, err := check(o)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのパッケージが DAO を import していれば失敗する", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "good")
			writeFile(t, o.imports, `{"ImportPath":"`+o.target+`"}{"ImportPath":"other","Imports":["`+queryPath+`"]}`)
			_, err := check(o)
			require.ErrorIs(t, err, errImported)
		})

		t.Run("import の一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "good")
			o.imports = "none"
			_, err := check(o)
			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("対象が一覧に無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			o := fixtureOptions(t, "good")
			o.target, o.imports = "none", ""
			_, err := check(o)
			require.ErrorIs(t, err, errNotListed)
		})
	})
}

func Test_splitList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カンマで分け、空を捨てる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a", "b"}, splitList("a,,b"))
			assert.Empty(t, splitList(""))
		})
	})
}

func Test_readList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルから読む", func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "list.json")
			writeFile(t, path, `{"ImportPath":"a"}`)
			got, err := readList(path)
			require.NoError(t, err)
			assert.Contains(t, got, "a")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := readList("none")
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_writeResult(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反を JSON で書く", func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "out.json")
			want := result{Files: 1, Violations: []violation{{File: "f.go", Line: 2, Rule: "r", Message: "m"}}}
			require.NoError(t, writeResult(path, want))
			assert.Equal(t, want, readResult(t, path))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けなければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, writeResult(t.TempDir(), result{}), "failed to write result")
		})
	})
}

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

func arguments(o options) []string {
	return []string{"-list", o.list, "-out", o.out, "-rdb", o.rdb, "-schema", o.schema, "-skip", strings.Join(o.skip, ",")}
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

		t.Run("違反が無ければ、合格の結果を書き、調べた数を出して 0 を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			o.skip = append(o.skip, fixtureRoot+"product/bad")
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 0, run(arguments(o), &stdout, &stderr))
			assert.Equal(t, result{Passed: true, Files: 4, Operations: 8, Violations: []violation{}}, readResult(t, o.out))
			assert.Equal(t, "DAO の書き方: 違反なし（4 ファイル、操作 8）\n", stdout.String())
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違反があれば、パッケージからの場所と規則を出して 1 を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 1, run(arguments(o), &stdout, &stderr))
			first, _, _ := strings.Cut(stdout.String(), "\n")
			assert.Equal(t, fixtureRoot+"product/bad/bad.go:15: model: GORM の型か関数を使っている: Model", first)
			res := readResult(t, o.out)
			assert.False(t, res.Passed)
			assert.Len(t, res.Violations, strings.Count(stdout.String(), "\n"))
		})

		t.Run("調べられなければ、理由を書いて 2 を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			o.skip = append(o.skip, fixtureRoot+"product")
			var stdout, stderr bytes.Buffer
			assert.Equal(t, 2, run(arguments(o), &stdout, &stderr))
			assert.Contains(t, stderr.String(), errIdle.Error())
			assert.Contains(t, readResult(t, o.out).ScopeError, errIdle.Error())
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

		t.Run("除くパッケージをカンマで分け、空を捨てる", func(t *testing.T) {
			t.Parallel()
			o, err := parseOptions([]string{"-list", "l", "-out", "o", "-rdb", "r", "-schema", "s", "-skip", "p,,q", "-allow-empty"}, &bytes.Buffer{})
			require.NoError(t, err)
			assert.Equal(t, options{list: "l", out: "o", rdb: "r", schema: "s", skip: []string{"p", "q"}, allowEmpty: true}, o)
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
			o := productOptions(t)
			o.skip = append(o.skip, fixtureRoot+"product/bad")
			assert.Equal(t, result{Passed: true, Files: 4, Operations: 8, Violations: []violation{}}, inspect(o))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧か schema を読めなければ、合格にせず理由を返す", func(t *testing.T) {
			t.Parallel()
			o := productOptions(t)
			o.schema = "none"
			res := inspect(o)
			assert.False(t, res.Passed)
			assert.Contains(t, res.ScopeError, "failed to read schema")
			assert.Contains(t, inspect(options{}).ScopeError, "failed to open package list")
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

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const ledgerRow = `- name: a.one
  sql: oneSQL
  function: repository.One
  owner: a
  purpose: DAO で書けない
  test: TestOne
`

// ledgerDir は、text を台帳として置いたフォルダを返します。
func ledgerDir(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ledgerFile), []byte(text), reportPerm))
	return dir
}

func ledgerUse(name, sql, function string) fixedUse {
	return fixedUse{violation: violation{File: "a/a.go", Line: 7}, name: name, sql: sql, function: function}
}

func Test_readLedger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行ごとの項目と場所を読む", func(t *testing.T) {
			t.Parallel()
			got, err := readLedger(filepath.Join(ledgerDir(t, ledgerRow+strings.ReplaceAll(ledgerRow, "a.one", "a.two")), ledgerFile))
			require.NoError(t, err)
			one := ledgerEntry{
				Name: "a.one", SQL: "oneSQL", Function: "repository.One", Owner: "a", Purpose: "DAO で書けない", Test: "TestOne", line: 1,
			}
			two := one
			two.Name, two.line = "a.two", 7
			assert.Equal(t, []ledgerEntry{one, two}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		refused := func(t *testing.T, text string, want error) {
			t.Helper()
			_, err := readLedger(filepath.Join(ledgerDir(t, text), ledgerFile))
			require.ErrorIs(t, err, want, text)
		}
		t.Run("無い", func(t *testing.T) {
			t.Parallel()
			_, err := readLedger("none")
			require.ErrorIs(t, err, os.ErrNotExist)
		})
		t.Run("1 つの空でない一覧でない", func(t *testing.T) {
			t.Parallel()
			for _, text := range []string{"", "[]\n", "a: b\n", ledgerRow + "---\n" + ledgerRow, ledgerRow + "  note: b\n", ledgerRow + "---\n: :\n"} {
				refused(t, text, errLedgerDocument)
			}
		})
		t.Run("空の項目がある", func(t *testing.T) {
			t.Parallel()
			refused(t, strings.Replace(ledgerRow, "DAO で書けない", `" "`, 1), errLedgerBlank)
			refused(t, strings.Replace(ledgerRow, "  owner: a\n", "", 1), errLedgerBlank)
		})
	})
}

func Test_ledgers_match(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳とコードが合うか、どちらも無ければ違反は無い。同じ関数の 2 か所は 1 行でよい", func(t *testing.T) {
			t.Parallel()
			l := &ledgers{names: map[string]string{}}
			one := ledgerUse("a.one", "oneSQL", "repository.One")
			got, err := l.match("a", ledgerDir(t, ledgerRow), []fixedUse{one, one}, []string{"TestOne"})
			require.NoError(t, err)
			assert.Empty(t, got)
			got, err = l.match("b", t.TempDir(), nil, nil)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳の行とコードが合わなければ、両方の場所を違反にする", func(t *testing.T) {
			t.Parallel()
			for _, u := range []fixedUse{
				ledgerUse("a.two", "oneSQL", "repository.One"), ledgerUse("a.one", "twoSQL", "repository.One"), ledgerUse("a.one", "oneSQL", "One"),
			} {
				l := &ledgers{names: map[string]string{}}
				got, err := l.match("a", ledgerDir(t, ledgerRow), []fixedUse{u}, []string{"TestOne"})
				require.NoError(t, err)
				assert.Equal(t, []violation{
					{File: "a/" + ledgerFile, Line: 1, Rule: ruleLedger, Message: "名前・SQL の定数・関数が合う固定の SQL が、コードに無い: a.one"},
					{File: "a/a.go", Line: 7, Rule: ruleLedger, Message: "固定の SQL が、台帳（fixed_sql.yaml）に無い: " + u.name},
				}, got)
			}
		})

		t.Run("ほかのパッケージと名前が重なるか、試験が無ければ違反にする", func(t *testing.T) {
			t.Parallel()
			l, uses := &ledgers{names: map[string]string{}}, []fixedUse{ledgerUse("a.one", "oneSQL", "repository.One")}
			_, err := l.match("b", ledgerDir(t, ledgerRow), uses, nil)
			require.NoError(t, err)
			got, err := l.match("a", ledgerDir(t, ledgerRow), uses, nil)
			require.NoError(t, err)
			assert.Equal(t, []violation{
				{File: "a/" + ledgerFile, Line: 1, Rule: ruleLedger, Message: "同じ名前の SQL が、ほかにもある: a.one（b）"},
				{File: "a/" + ledgerFile, Line: 1, Rule: ruleLedger, Message: "試験が、同じパッケージに無い: TestOne"},
			}, got)
		})

		t.Run("読めない台帳は誤りにする", func(t *testing.T) {
			t.Parallel()
			_, err := (&ledgers{}).match("a", ledgerDir(t, "[]"), nil, nil)
			require.ErrorIs(t, err, errLedgerDocument)
		})
	})
}

func Test_ledgers_stray(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("照らし合わせた台帳だけなら誤りにしない", func(t *testing.T) {
			t.Parallel()
			dir := ledgerDir(t, ledgerRow)
			require.NoError(t, (&ledgers{read: []string{filepath.Join(dir, ledgerFile)}}).stray(dir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("照らし合わせていない台帳と、読めないフォルダは誤りにする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, (&ledgers{}).stray(ledgerDir(t, ledgerRow)), errLedgerStray)
			require.ErrorIs(t, (&ledgers{}).stray("none"), os.ErrNotExist)
		})
	})
}

func Test_unit_tests(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試験のファイルにある、試験の名前の関数だけを返す", func(t *testing.T) {
			t.Parallel()
			units, err := loadUnits(fixtureList(t), fixtureRoot+"product/good")
			require.NoError(t, err)
			var got []string
			for _, u := range units {
				got = append(got, u.tests()...)
			}
			assert.Equal(t, []string{"TestStore_Count"}, got)
		})
	})
}

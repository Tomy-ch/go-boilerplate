package txpoc_test

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const dmlRoot = "../../../../database/dml"

type missingDir struct{}

func (missingDir) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

func sqlTree(t *testing.T, root string) fstest.MapFS {
	t.Helper()
	tree := fstest.MapFS{}
	for depth := range 4 {
		matches, err := pkgfs.OS{}.Glob(filepath.Join(root, strings.Repeat("*/", depth)+"*.sql"))
		require.NoError(t, err)
		for _, m := range matches {
			b, err := pkgfs.OS{}.ReadFile(m)
			require.NoError(t, err)
			rel, err := filepath.Rel(root, m)
			require.NoError(t, err)
			tree[filepath.ToSlash(rel)] = &fstest.MapFile{Data: b}
		}
	}
	require.NotEmpty(t, tree)
	return tree
}

func loadLedger(t *testing.T) []txpoc.LedgerEntry {
	t.Helper()
	raw, err := pkgfs.OS{}.ReadFile("testdata/ledger.json")
	require.NoError(t, err)
	var doc struct {
		Entries []txpoc.LedgerEntry `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	return doc.Entries
}

func TestTxPoCLedger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳は database/dml から再抽出した (file, name) と双方向に差分 0・重複 0", func(t *testing.T) {
			t.Parallel()

			extracted, err := txpoc.ExtractNamedQueries(sqlTree(t, dmlRoot), "database/dml")
			require.NoError(t, err)

			diff := txpoc.CompareLedger(loadLedger(t), extracted)
			assert.True(t, diff.Empty(), "%+v", diff)
		})
	})
}

func TestExtractNamedQueries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL ファイルの名前付き問合せを経路から区分して抜き出す", func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{
				"repository/a/x.sql":       {Data: []byte("-- name: GetX :one\nSELECT 1;\n-- name: ListX :many\nSELECT 1;\n")},
				"system_cqrs/outbox/y.sql": {Data: []byte("-- name: EmitY :exec\nSELECT 1;\n")},
				"repository/a/README.md":   {Data: []byte("-- name: NotSQL :one\n")},
			}

			got, err := txpoc.ExtractNamedQueries(fsys, "database/dml")
			require.NoError(t, err)
			assert.ElementsMatch(t, []txpoc.LedgerEntry{
				{File: "database/dml/repository/a/x.sql", Name: "GetX", Kind: ":one", Area: "repository", Category: "M1"},
				{File: "database/dml/repository/a/x.sql", Name: "ListX", Kind: ":many", Area: "repository", Category: "M1"},
				{File: "database/dml/system_cqrs/outbox/y.sql", Name: "EmitY", Kind: ":exec", Area: "system_cqrs", Category: "M2"},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない根は失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := txpoc.ExtractNamedQueries(missingDir{}, "x")
			require.Error(t, err)
		})
	})
}

func TestCompareLedger(t *testing.T) {
	t.Parallel()

	a := txpoc.LedgerEntry{File: "f.sql", Name: "A", Kind: ":one", Area: "repository", Category: "M1"}
	b := txpoc.LedgerEntry{File: "f.sql", Name: "B", Kind: ":one", Area: "repository", Category: "M1"}
	key := func(e txpoc.LedgerEntry) txpoc.LedgerKey { return txpoc.LedgerKey{File: e.File, Name: e.Name} }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ集合なら差分なし", func(t *testing.T) {
			t.Parallel()
			assert.True(t, txpoc.CompareLedger([]txpoc.LedgerEntry{a, b}, []txpoc.LedgerEntry{b, a}).Empty())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳に無い SQL は Missing", func(t *testing.T) {
			t.Parallel()
			d := txpoc.CompareLedger([]txpoc.LedgerEntry{a}, []txpoc.LedgerEntry{a, b})
			assert.Equal(t, []txpoc.LedgerKey{key(b)}, d.Missing)
		})

		t.Run("DML から消えた台帳の行は Extra", func(t *testing.T) {
			t.Parallel()
			d := txpoc.CompareLedger([]txpoc.LedgerEntry{a, b}, []txpoc.LedgerEntry{a})
			assert.Equal(t, []txpoc.LedgerKey{key(b)}, d.Extra)
		})

		t.Run("台帳の重複は Duplicates", func(t *testing.T) {
			t.Parallel()
			d := txpoc.CompareLedger([]txpoc.LedgerEntry{a, a}, []txpoc.LedgerEntry{a})
			assert.Equal(t, []txpoc.LedgerKey{key(a)}, d.Duplicates)
		})

		t.Run("抽出側の重複も Duplicates", func(t *testing.T) {
			t.Parallel()
			d := txpoc.CompareLedger([]txpoc.LedgerEntry{a}, []txpoc.LedgerEntry{a, a})
			assert.Equal(t, []txpoc.LedgerKey{key(a)}, d.Duplicates)
		})

		t.Run("区分が経路から導いたものと違えば Mismatched", func(t *testing.T) {
			t.Parallel()
			wrong := a
			wrong.Category = "M2"
			d := txpoc.CompareLedger([]txpoc.LedgerEntry{wrong}, []txpoc.LedgerEntry{a})
			assert.Equal(t, []txpoc.LedgerKey{key(a)}, d.Mismatched)
		})
	})
}

func TestLedgerDiff_Empty(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの欄も空なら真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, txpoc.LedgerDiff{}.Empty())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれか 1 欄でも埋まっていれば偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, txpoc.LedgerDiff{Extra: []txpoc.LedgerKey{{File: "f", Name: "n"}}}.Empty())
		})
	})
}

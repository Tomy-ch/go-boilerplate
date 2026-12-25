package txpoc_test

// sample-api:begin
import (
	"encoding/json"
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

// sample-api:end

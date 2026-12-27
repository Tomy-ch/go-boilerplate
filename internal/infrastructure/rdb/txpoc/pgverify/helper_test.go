package pgverify

import (
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const miniExpectations = `{
  "baseCommit": "base",
  "fixedVersions": {"go": "1"},
  "formConditions": {"typecheck": "型の検査を必ず掛ける"},
  "cases": [
    {"id": "PG-A01", "criterion": 1, "track": "sql", "subCases": [
      {"id": "get", "contract": {"rows": 1, "amount": "0.100000000000000001"}, "requiredEvents": ["sent"], "absentEvents": ["txRollback"],
       "forms": {"predicted": "gen", "allowed": {"gen": "typecheck"}, "forbidden": ["raw"]}}]},
    {"id": "PG-R01", "criterion": 8, "track": "copy", "subCases": [
      {"id": "panic", "contract": {"returned": true}, "requiredEvents": [], "absentEvents": [],
       "forms": {"predicted": "none", "allowed": {"none": null}, "forbidden": []}},
      {"id": "goexit", "contract": {"returned": true}, "requiredEvents": [], "absentEvents": [],
       "forms": {"predicted": "none", "allowed": {"none": null}, "forbidden": []}}]}
  ]
}`

var errFiles = xerrors.New("file operation failed")

var _ pkgfs.FS = (*memFiles)(nil)

type memFiles struct {
	files     map[string][]byte
	failRead  string
	failWrite string
}

type missingFS struct{}

type unreadableFS struct{ fstest.MapFS }

func (missingFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

func (unreadableFS) ReadFile(string) ([]byte, error) { return nil, errFiles }

func newMemFiles() *memFiles { return &memFiles{files: map[string][]byte{}} }

func (m *memFiles) ReadFile(name string) ([]byte, error) {
	if name == m.failRead {
		return nil, errFiles
	}
	b, ok := m.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return b, nil
}

func (m *memFiles) WriteFile(name string, data []byte, _ fs.FileMode) error {
	if name == m.failWrite {
		return errFiles
	}
	m.files[name] = data
	return nil
}

func (*memFiles) Glob(string) ([]string, error) { return nil, nil }

func (*memFiles) MkdirAll(string, fs.FileMode) error { return nil }

func miniSpec(t *testing.T) Expectations {
	t.Helper()
	exp, err := LoadExpectations([]byte(miniExpectations))
	require.NoError(t, err)
	return exp
}

func getRecord() Record {
	return Record{
		CaseID: "PG-A01", SubCaseID: "get", TestName: "TestGet", Reached: true, Form: "gen",
		Observed: map[string]any{"rows": json.Number("1"), "amount": "0.100000000000000001"},
		Events:   []Event{{EventSeq: 1, Kind: "sent"}},
	}
}

func copyRecord(sub string) Record {
	return Record{
		CaseID: "PG-R01", SubCaseID: sub, TestName: "TestRaw/" + sub, Reached: true, Form: "none",
		Observed: map[string]any{"returned": true},
	}
}

func miniTests() map[string]string {
	return map[string]string{"PG-A01": "TestGet", "PG-R01": "TestRaw", "PG-S02": "TestRaw"}
}

func allRecords() []Record {
	return []Record{getRecord(), copyRecord("panic"), copyRecord("goexit")}
}

func passedLog() TestLog {
	return TestLog{
		tests:    map[string]string{"TestGet": actionPass, "TestRaw/panic": actionPass, "TestRaw/goexit": actionPass},
		packages: map[string]string{"pkg": actionPass},
	}
}

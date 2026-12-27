// Package pgverify は、PostgreSQL 固有機能の PoC の記録を書き、固定した期待値と照合して区分を決めます。
package pgverify

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"
)

const (
	recordPerm    = 0o600
	recordExt     = ".json"
	pathSeparator = "__"
)

// Write が、何も書かずに返すエラーです。
var (
	ErrInvalidID = xerrors.New("invalid case id")
	ErrDuplicate = xerrors.New("record already exists")
)

var idPattern = regexp.MustCompile(`^PG-[A-Z][0-9]{2}(/[a-z0-9]+(-[a-z0-9]+)*)+$`)

// Event は、DB との通信で観測した 1 つの出来事です。番号は 1 から始まり、TxSeq の 0 は tx の外を表します。bind の値は持ちません。
type Event struct {
	Attempt       int    `json:"attempt"`
	TxSeq         int    `json:"txSeq"`
	ConnSeq       int    `json:"connSeq"`
	OpSeq         int    `json:"opSeq"`
	EventSeq      int    `json:"eventSeq"`
	Kind          string `json:"kind"`
	SQLShape      string `json:"sqlShape,omitempty"`
	BindCount     *int   `json:"bindCount,omitempty"`
	RowsAffected  *int64 `json:"rowsAffected,omitempty"`
	RowsReturned  *int64 `json:"rowsReturned,omitempty"`
	BusinessCount *int64 `json:"businessCount,omitempty"`
	SQLState      string `json:"sqlState,omitempty"`
}

// Record は、1 つの子ケースの観測です。Reached は、確かめたい場所まで実際に進んだかを表します。
type Record struct {
	CaseID    string         `json:"caseId"`
	SubCaseID string         `json:"subCaseId"`
	TestName  string         `json:"testName"`
	Reached   bool           `json:"reached"`
	Form      string         `json:"form"`
	Observed  map[string]any `json:"observed"`
	Events    []Event        `json:"events"`
	Observers []string       `json:"observers"`
}

// Recorder は、子ケースごとに 1 つのファイルへ記録を書きます。並行に使えます。
type Recorder struct {
	mu    sync.Mutex
	files pkgfs.FS
	dir   string
}

// NewRecorder は、dir の直下に書く Recorder を作ります。dir は作りません。
func NewRecorder(files pkgfs.FS, dir string) *Recorder {
	return &Recorder{files: files, dir: dir}
}

// ID は、親と子の ID を / でつないだものです。
func (r Record) ID() string { return r.CaseID + "/" + r.SubCaseID }

// Write は r を書きます。同じ ID の記録が既にあれば、上書きせずに ErrDuplicate を返します。
func (w *Recorder) Write(r Record) error {
	if !idPattern.MatchString(r.ID()) {
		return xerrors.Wrap(ErrInvalidID, r.ID())
	}
	b, err := json.Marshal(r)
	if err != nil {
		return xerrors.Wrap(err, "failed to marshal record")
	}
	name := filepath.Join(w.dir, strings.ReplaceAll(r.ID(), "/", pathSeparator)+recordExt)

	w.mu.Lock()
	defer w.mu.Unlock()
	switch _, err := w.files.ReadFile(name); {
	case err == nil:
		return xerrors.Wrap(ErrDuplicate, r.ID())
	case !xerrors.Is(err, fs.ErrNotExist):
		return xerrors.Wrap(err, "failed to look for an existing record")
	}
	return w.files.WriteFile(name, b, recordPerm)
}

func loadRecords(fsys fs.FS) ([]Record, [][]byte, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, nil, xerrors.Wrap(err, "failed to read record directory")
	}
	var records []Record
	var sources [][]byte
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != recordExt {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, nil, xerrors.Wrap(err, "failed to read "+e.Name())
		}
		var r Record
		if err := decodeExact(b, &r); err != nil {
			return nil, nil, xerrors.Wrap(err, "failed to parse "+e.Name())
		}
		records = append(records, r)
		sources = append(sources, b)
	}
	return records, sources, nil
}

func decodeExact(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(v)
}

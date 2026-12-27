// Package pgverify は、PostgreSQL 固有機能の PoC の記録を書き、固定した期待値と照合して区分を決めます。
package pgverify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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

// ErrInvalidID は ID の形の違いを、ErrDuplicate は同じ ID の記録が 2 つあることを示します。
var (
	ErrInvalidID = xerrors.New("invalid case id")
	ErrDuplicate = xerrors.New("record already exists")

	errDuplicateKey = xerrors.New("duplicate key in a JSON object")
	errUnreadable   = xerrors.New("failed to read a record")
	errMalformed    = xerrors.New("failed to parse a record")
	errTrailingData = xerrors.New("unexpected data after the JSON value")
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

// Recorder は、子ケースごとに 1 つのファイルへ記録を書きます。並行に使えますが、1 つの保存先に使う Recorder は 1 つだけです。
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

// loadRecords は、記録と、その元の本文を返します。エラーには、秘匿の検査の前なので、ファイル名も本文も載せません。
func loadRecords(fsys fs.FS) ([]Record, [][]byte, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, nil, xerrors.Wrap(err, "failed to read record directory")
	}
	var records []Record
	var sources [][]byte
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != recordExt {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, nil, errUnreadable
		}
		var r Record
		if err := decodeExact(b, &r); err != nil {
			return nil, nil, errMalformed
		}
		if !idPattern.MatchString(r.ID()) {
			return nil, nil, ErrInvalidID
		}
		if seen[r.ID()] {
			return nil, nil, xerrors.Wrap(ErrDuplicate, r.ID())
		}
		seen[r.ID()] = true
		records = append(records, r)
		sources = append(sources, b)
	}
	return records, sources, nil
}

// decodeExact は、b がちょうど 1 つの JSON の値のときだけ、数値の桁を落とさずに v へ読みます。
func decodeExact(b []byte, v any) error {
	if err := rejectDuplicateKeys(json.NewDecoder(bytes.NewReader(b))); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		return errTrailingData
	}
	return nil
}

// rejectDuplicateKeys は、dec の次の値を読み、同じオブジェクトに同じ名前の項目が 2 つあれば失敗します。
// encoding/json は項目の名前の大文字と小文字を区別しないので、ここでも区別しません。
func rejectDuplicateKeys(dec *json.Decoder) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name := strings.ToLower(strings.ToUpper(fmt.Sprint(key)))
			if seen[name] {
				return errDuplicateKey
			}
			seen[name] = true
		}
		if err := rejectDuplicateKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

package sqlaudit

import (
	"bytes"
	"encoding/json"
	"io"

	"go-boilerplate/pkg/xerrors"
)

const (
	opBatch         = "batch"
	prepareAny      = "any"
	defaultNotices  = 1
	unspecifiedConn = 0
)

var (
	// ErrInvalidSpec は、期待値のファイルが照合に使えないことを示します。
	ErrInvalidSpec = xerrors.New("invalid audit expectations")

	errTrailingData = xerrors.New("unexpected data after the JSON value")
)

// Spec は、手で固定した期待値です。
type Spec struct {
	BaseCommit        string            `json:"baseCommit"`
	FixedVersions     map[string]string `json:"fixedVersions"`
	RequiredObservers []string          `json:"requiredObservers"`
	LibraryFacts      []LibraryFact     `json:"libraryFacts"`
	Limits            []string          `json:"limits"`
	Shapes            map[string]string `json:"shapes"`
	Cases             []CaseSpec        `json:"cases"`
	P1                []Condition       `json:"p1"`
	ExcludedQueries   []ExcludedQueries `json:"excludedQueryNames"`
	Corrections       []Correction      `json:"corrections"`
}

// Correction は、固定した後に期待値を変えた理由です。
type Correction struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// LibraryFact は、正しい動きではなく、その版で見られる事実です。
type LibraryFact struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Status    string `json:"status"`
	Statement string `json:"statement"`
}

// CaseSpec は、1 つのケースの期待値です。Product のケースは、製品の操作を流し、query_name と親の span の名前も照合します。
type CaseSpec struct {
	ID       string        `json:"id"`
	Note     string        `json:"note"`
	Product  bool          `json:"product"`
	P1       []string      `json:"p1"`
	SubCases []SubCaseSpec `json:"subCases"`
}

// SubCaseSpec は、1 つの区間の期待値です。
type SubCaseSpec struct {
	ID          string         `json:"id"`
	LibraryFact string         `json:"libraryFact"`
	Decision    string         `json:"decision"`
	Rows        map[string]int `json:"rows"`
	Facts       map[string]any `json:"facts"`
	Ops         []OpSpec       `json:"ops"`
}

// StatementSpec は、1 つの文の期待値です。Shape は Spec.Shapes の名前です。
type StatementSpec struct {
	Shape            string   `json:"shape"`
	QueryName        string   `json:"queryName"`
	Bind             int      `json:"bind"`
	Evidence         []string `json:"evidence"`
	OptionalEvidence []string `json:"optionalEvidence"`
	Outcome          string   `json:"outcome"`
	SQLState         string   `json:"sqlState"`
	RowsAffected     *int64   `json:"rowsAffected"`
	RowsReturned     *int64   `json:"rowsReturned"`
	BusinessCount    *int64   `json:"businessCount"`
}

// OpSpec は、1 つの操作の期待値です。ConnSeq を省くと接続の番号を照合せず、EndNotices を省くと 1 回です。
type OpSpec struct {
	StatementSpec

	OpSeq           int              `json:"opSeq"`
	ParentName      string           `json:"parentName"`
	Attempt         int              `json:"attempt"`
	TxSeq           int              `json:"txSeq"`
	ConnSeq         int              `json:"connSeq"`
	Op              string           `json:"op"`
	Tx              string           `json:"tx"`
	Prepare         string           `json:"prepare"`
	PrepareShape    string           `json:"prepareShape"`
	EndNotices      *int             `json:"endNotices"`
	SpanUnfinished  bool             `json:"spanUnfinished"`
	ConnectionError *ConnectionError `json:"connectionError"`
	Batch           []BatchSpec      `json:"batch"`
}

// BatchSpec は、Batch の中の 1 つの文の期待値です。
type BatchSpec struct {
	StatementSpec

	BatchSeq int  `json:"batchSeq"`
	NoSpan   bool `json:"noSpan"`
}

// LoadSpec は、期待値を読みます。知らない項目がある、ケースが無い、区間が無いか重なる、製品の区間に操作が無い、文の名前が一覧に無い、query_name と親の名前の有無が
// ケースの種類に合わない、または P1 か query_name の表に不備があるかケースと食い違えば、ErrInvalidSpec を返します。
func LoadSpec(b []byte) (Spec, error) {
	var s Spec
	if err := decodeStrict(b, &s); err != nil {
		return Spec{}, xerrors.Join(ErrInvalidSpec, err)
	}
	if err := s.checkCases(); err != nil {
		return Spec{}, err
	}
	if err := s.checkConditions(); err != nil {
		return Spec{}, err
	}
	if err := s.checkQueryNames(); err != nil {
		return Spec{}, err
	}
	return s, nil
}

func (s Spec) checkCases() error {
	if len(s.Cases) == 0 {
		return xerrors.Wrap(ErrInvalidSpec, "no cases")
	}
	seen := map[string]bool{}
	for _, c := range s.Cases {
		if len(c.SubCases) == 0 {
			return xerrors.Wrap(ErrInvalidSpec, "no sub cases in "+c.ID)
		}
		for _, sub := range c.SubCases {
			id := recordID(c.ID, sub.ID)
			if seen[id] {
				return xerrors.Wrap(ErrInvalidSpec, "duplicated "+id)
			}
			seen[id] = true
			if c.Product && len(sub.Ops) == 0 {
				return xerrors.Wrap(ErrInvalidSpec, "no operations in "+id)
			}
			if err := s.checkOperations(sub.Ops, c.Product); err != nil {
				return xerrors.Wrap(err, id)
			}
		}
	}
	return nil
}

func (s Spec) checkOperations(ops []OpSpec, product bool) error {
	for _, op := range ops {
		if !s.knowsShapes(op) {
			return xerrors.Wrap(ErrInvalidSpec, "unknown shape")
		}
		if !op.namedFor(product) {
			return xerrors.Wrap(ErrInvalidSpec, "query name or parent name does not fit")
		}
	}
	return nil
}

func (s Spec) knowsShapes(op OpSpec) bool {
	names := []string{op.Shape}
	if op.Op == opBatch {
		names = nil
	}
	if op.PrepareShape != "" {
		names = append(names, op.PrepareShape)
	}
	for _, b := range op.Batch {
		names = append(names, b.Shape)
	}
	for _, name := range names {
		if _, ok := s.Shapes[name]; !ok {
			return false
		}
	}
	return true
}

func (op OpSpec) namedFor(product bool) bool {
	if !product {
		return op.QueryName == "" && op.ParentName == ""
	}
	return op.ParentName != "" && (op.QueryName == "") == txControl[op.Shape]
}

func recordID(caseID, subCaseID string) string { return caseID + "/" + subCaseID }

func decodeRecord(b []byte) (Record, error) {
	var r Record
	if err := decodeStrict(b, &r); err != nil {
		return Record{}, xerrors.Wrap(err, "failed to parse record")
	}
	return r, nil
}

func decodeStrict(b []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		return errTrailingData
	}
	return nil
}

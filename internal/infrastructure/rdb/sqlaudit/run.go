package sqlaudit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"
)

// Run の終了コードです。
const (
	ExitOK        = 0
	ExitFailure   = 1
	ExitViolation = 2
	ExitSecret    = 3
	ExitUsage     = 64
	filePerm      = 0o600
	runArgs       = 3
)

var (
	// ErrDuplicatedRecord は、同じ区間の記録がすでに書かれていることを示します。
	ErrDuplicatedRecord = xerrors.New("duplicated audit record")

	// ErrInvalidID は、区間の ID がファイル名に使えない形であることを示します。
	ErrInvalidID = xerrors.New("invalid audit record id")

	idPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// Env は、Run が使う外部の入出力です。
type Env struct {
	Getenv func(string) string
	Files  pkgfs.FS
	DirFS  func(string) fs.FS
	Stderr io.Writer
}

// Verified は、監査を通った記録です。照合した期待値のファイルの SHA-256 と、走らせたコードを添えます。
type Verified struct {
	ExpectationsSHA256 string            `json:"expectationsSha256"`
	Source             Source            `json:"source"`
	FixedVersions      map[string]string `json:"fixedVersions"`
	LibraryFacts       []LibraryFact     `json:"libraryFacts"`
	Limits             []string          `json:"limits"`
	Records            []VerifiedRecord  `json:"records"`
}

// VerifiedRecord は、監査を通った 1 つの区間の記録と件数です。
type VerifiedRecord struct {
	Record

	Counts Counts `json:"counts"`
}

// Write は、r を dir/<CaseID>-<SubCaseID>.json に書きます。
// どちらかの ID が空か、ASCII の英数字以外を含めば ErrInvalidID を、同じ区間のファイルがすでにあれば
// ErrDuplicatedRecord を返し、何も書きません。
func Write(files pkgfs.FS, dir string, r Record) error {
	if !idPattern.MatchString(r.CaseID) || !idPattern.MatchString(r.SubCaseID) {
		return ErrInvalidID
	}
	b, err := json.Marshal(r)
	if err != nil {
		return xerrors.Wrap(err, "failed to marshal record")
	}
	name := filepath.Join(dir, r.CaseID+"-"+r.SubCaseID+".json")
	switch _, err := files.ReadFile(name); {
	case err == nil:
		return xerrors.Wrap(ErrDuplicatedRecord, name)
	case !xerrors.Is(err, fs.ErrNotExist):
		return xerrors.Wrap(err, "failed to look for an earlier record")
	}
	return files.WriteFile(name, b, filePerm)
}

// Run は、sqlauditverify の本体です。args は期待値、記録のフォルダ、出力先です。
// 記録にも出力にも DB のパスワードと接続文字列が無く、どの記録も走らせた commit の物で、照合もすべて一致したときだけ出力を書きます。
// Stderr に観測した値は出しません。
func Run(args []string, env Env) int {
	if len(args) != runArgs {
		return env.fail(ExitUsage, "usage: sqlauditverify <expectations.json> <raw-dir> <verified.json>")
	}
	source, err := sourceOf(env.Getenv)
	if err != nil {
		return env.fail(ExitFailure, err.Error())
	}
	expectations, err := env.Files.ReadFile(args[0])
	if err != nil {
		return env.fail(ExitFailure, "failed to read expectations")
	}
	spec, err := LoadSpec(expectations)
	if err != nil {
		return env.fail(ExitFailure, err.Error())
	}
	sources, err := readSources(env.DirFS(args[1]))
	if err != nil {
		return env.fail(ExitFailure, "failed to read records")
	}
	secrets := []string{env.Getenv("DB_PASSWORD"), "postgres://", "postgresql://"}
	if containsAny(sources, secrets) {
		return env.fail(ExitSecret, "secret found in records")
	}
	records := make([]Record, 0, len(sources))
	for _, b := range sources {
		r, err := decodeRecord(b)
		if err != nil {
			return env.fail(ExitFailure, "failed to parse records")
		}
		records = append(records, r)
	}
	if found := append(Verify(spec, records), verifySource(spec, source, records)...); len(found) > 0 {
		for _, v := range found {
			_, _ = fmt.Fprintf(env.Stderr, "%s case=%s/%s op=%d batch=%d %s\n",
				v.Reason, v.CaseID, v.SubCaseID, v.OpSeq, v.BatchSeq, v.Detail)
		}
		return ExitViolation
	}
	return env.writeVerified(args[2], newVerified(spec, expectations, source, records), secrets)
}

func (e Env) writeVerified(name string, v Verified, secrets []string) int {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return e.fail(ExitFailure, "failed to marshal verified records")
	}
	if containsAny([][]byte{out}, secrets) {
		return e.fail(ExitSecret, "secret found in verified records")
	}
	if err := e.Files.WriteFile(name, out, filePerm); err != nil {
		return e.fail(ExitFailure, "failed to write verified records")
	}
	return ExitOK
}

func (e Env) fail(code int, message string) int {
	_, _ = fmt.Fprintln(e.Stderr, message)
	return code
}

func readSources(fsys fs.FS) ([][]byte, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read record directory")
	}
	var sources [][]byte
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".json" {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to read record")
		}
		sources = append(sources, b)
	}
	return sources, nil
}

func containsAny(sources [][]byte, secrets []string) bool {
	for _, b := range sources {
		for _, s := range secrets {
			if s != "" && strings.Contains(string(b), s) {
				return true
			}
		}
	}
	return false
}

func newVerified(spec Spec, expectations []byte, source Source, records []Record) Verified {
	sum := sha256.Sum256(expectations)
	v := Verified{
		ExpectationsSHA256: hex.EncodeToString(sum[:]), Source: source,
		FixedVersions: spec.FixedVersions, LibraryFacts: spec.LibraryFacts, Limits: spec.Limits,
		Records: make([]VerifiedRecord, 0, len(records)),
	}
	for _, r := range records {
		v.Records = append(v.Records, VerifiedRecord{Record: r, Counts: CountOf(r.Events)})
	}
	return v
}

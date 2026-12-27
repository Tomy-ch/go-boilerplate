// Package evidence は、tx 所有権 PoC の生の証跡を期待値と照合し、許可した値だけを写します。
package evidence

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"
)

// Run の終了コードです。
const (
	ExitOK         = 0
	ExitFailure    = 1
	ExitIncomplete = 2
	ExitSecret     = 3
	ExitUsage      = 64
	filePerm       = 0o600
	runArgs        = 3
)

// ErrInvalidCaseID は、ケース ID がファイル名に使えない形であることを示します。
var ErrInvalidCaseID = xerrors.New("invalid case id")

var caseIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// Raw は、テストが書き出した 1 ケースの生の証跡です。Source は、LoadRaw が読んだ元のバイト列です。
type Raw struct {
	CaseID   string         `json:"caseId"`
	TestName string         `json:"testName"`
	Observed map[string]any `json:"observed"`
	Source   []byte         `json:"-"`
}

// Verified は、Sanitize を通した 1 ケースの証跡です。
type Verified struct {
	CaseID   string         `json:"caseId"`
	TestName string         `json:"testName"`
	Observed map[string]any `json:"observed"`
}

// Spec は、必須のケースと、文字列のまま写してよい項目です。
type Spec struct {
	Required []string
	Strings  map[string]bool
}

// Report は、照合の結果です。
type Report struct {
	Missing    []string   `json:"missing"`
	Unexpected []string   `json:"unexpected"`
	SecretHits []string   `json:"secretHits"`
	Cases      []Verified `json:"cases"`
}

// Env は、Run が使う外部の入出力です。
type Env struct {
	Getenv func(string) string
	Files  pkgfs.FS
	DirFS  func(string) fs.FS
	Stderr io.Writer
}

// Complete は、必須のケースがすべてそろい、一覧に無いケースが無いかを返します。
func (r Report) Complete() bool { return len(r.Missing) == 0 && len(r.Unexpected) == 0 }

// Clean は、秘匿の文字列を含む生の証跡が無いかを返します。
func (r Report) Clean() bool { return len(r.SecretHits) == 0 }

// LoadSpec は、expectations.json から requiredCases と evidenceAllowlist を読みます。
func LoadSpec(expectations []byte) (Spec, error) {
	var doc struct {
		RequiredCases []struct {
			ID string `json:"id"`
		} `json:"requiredCases"`
		EvidenceAllowlist []string `json:"evidenceAllowlist"`
	}
	if err := json.Unmarshal(expectations, &doc); err != nil {
		return Spec{}, xerrors.Wrap(err, "failed to parse expectations")
	}
	spec := Spec{Strings: map[string]bool{}}
	for _, c := range doc.RequiredCases {
		spec.Required = append(spec.Required, c.ID)
	}
	for _, s := range doc.EvidenceAllowlist {
		spec.Strings[s] = true
	}
	return spec, nil
}

// LoadRaw は、fsys の直下の .json を生の証跡として読みます。
func LoadRaw(fsys fs.FS) ([]Raw, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read evidence directory")
	}
	var raws []Raw
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".json" {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to read "+e.Name())
		}
		var r Raw
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, xerrors.Wrap(err, "failed to parse "+e.Name())
		}
		r.Source = b
		raws = append(raws, r)
	}
	return raws, nil
}

// Verify は、生の証跡を spec と照合し、秘匿の文字列を各証跡の Source から探します。
func Verify(spec Spec, raws []Raw, secrets []string) Report {
	var rep Report
	required := map[string]bool{}
	for _, id := range spec.Required {
		required[id] = true
	}
	seen := map[string]bool{}
	for _, r := range raws {
		if !required[r.CaseID] {
			rep.Unexpected = append(rep.Unexpected, r.CaseID)
			continue
		}
		seen[r.CaseID] = true
		rep.Cases = append(rep.Cases, Verified{CaseID: r.CaseID, TestName: r.TestName, Observed: Sanitize(r.Observed, spec.Strings)})
	}
	for _, id := range spec.Required {
		if !seen[id] {
			rep.Missing = append(rep.Missing, id)
		}
	}
	rep.SecretHits = scanSecrets(raws, secrets)
	sort.Slice(rep.Cases, func(i, j int) bool { return rep.Cases[i].CaseID < rep.Cases[j].CaseID })
	return rep
}

// Sanitize は、真偽値と数値、数値だけの表、および stringFields の項目の文字列だけを写します。
func Sanitize(observed map[string]any, stringFields map[string]bool) map[string]any {
	out := map[string]any{}
	for k, v := range observed {
		if kept, ok := sanitizeValue(k, v, stringFields); ok {
			out[k] = kept
		}
	}
	return out
}

func sanitizeValue(key string, v any, stringFields map[string]bool) (any, bool) {
	switch x := v.(type) {
	case bool, float64:
		return x, true
	case string:
		return x, stringFields[key]
	case map[string]any:
		inner := map[string]any{}
		for k, iv := range x {
			if n, ok := iv.(float64); ok {
				inner[k] = n
			}
		}
		return inner, true
	default:
		return nil, false
	}
}

func scanSecrets(raws []Raw, secrets []string) []string {
	var hits []string
	for _, r := range raws {
		text := string(r.Source)
		for _, s := range secrets {
			if s != "" && strings.Contains(text, s) {
				hits = append(hits, r.CaseID)
				break
			}
		}
	}
	return hits
}

// Write は、1 ケースの生の証跡を dir/<CaseID>.json に書きます。CaseID が英数字とハイフン以外を含めば
// ErrInvalidCaseID を返し、何も書きません。
func Write(files pkgfs.FS, dir string, r Raw) error {
	if !caseIDPattern.MatchString(r.CaseID) {
		return xerrors.Wrap(ErrInvalidCaseID, r.CaseID)
	}
	b, err := json.Marshal(r)
	if err != nil {
		return xerrors.Wrap(err, "failed to marshal evidence")
	}
	return files.WriteFile(filepath.Join(dir, r.CaseID+".json"), b, filePerm)
}

// Run は、txpocverify の本体です。照合が完全で秘匿が無いときだけ、検査済みの写しを args[2] に書きます。
func Run(args []string, env Env) int {
	stderr := env.Stderr
	if len(args) != runArgs {
		_, _ = fmt.Fprintln(stderr, "usage: txpocverify <expectations.json> <raw-dir> <verified.json>")
		return ExitUsage
	}
	expectations, err := env.Files.ReadFile(args[0])
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	spec, err := LoadSpec(expectations)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	raws, err := LoadRaw(env.DirFS(args[1]))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	rep := Verify(spec, raws, []string{env.Getenv("DB_PASSWORD"), "postgres://", "postgresql://"})
	_, _ = fmt.Fprintf(stderr, "missing=%v unexpected=%v secretHits=%v\n", rep.Missing, rep.Unexpected, rep.SecretHits)
	if !rep.Clean() {
		return ExitSecret
	}
	if !rep.Complete() {
		return ExitIncomplete
	}
	out, err := json.MarshalIndent(rep.Cases, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	if err := env.Files.WriteFile(args[2], out, filePerm); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	return ExitOK
}

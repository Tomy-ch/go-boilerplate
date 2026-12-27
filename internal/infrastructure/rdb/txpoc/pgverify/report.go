package pgverify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"
)

// Run の終了コードです。ExitIncomplete は不成立か未検証があることを、ExitSecret は秘匿の値を見つけて何も書かなかったことを表します。
const (
	ExitOK         = 0
	ExitFailure    = 1
	ExitIncomplete = 2
	ExitSecret     = 3
	ExitUsage      = 64

	runArgs = 4
)

// Report は、照合の結果の全体です。
type Report struct {
	Commit             string            `json:"commit"`
	BaseCommit         string            `json:"baseCommit"`
	ExpectationsSHA256 string            `json:"expectationsSha256"`
	FixedVersions      map[string]string `json:"fixedVersions"`
	TestsHealthy       bool              `json:"testsHealthy"`
	Tracks             map[string]*Track `json:"tracks"`
	Unexpected         []string          `json:"unexpected"`
	Cases              []CaseResult      `json:"cases"`
}

// Track は、SQL か COPY の一方の、親ケースの区分の数と、採用を止めるかです。
type Track struct {
	Counts        map[Class]int `json:"counts"`
	StopsAdoption bool          `json:"stopsAdoption"`
}

// CaseResult は、親ケースの結果です。Class は、子のうち最も悪い区分です。
type CaseResult struct {
	ID        string   `json:"id"`
	Criterion int      `json:"criterion"`
	Track     string   `json:"track"`
	Class     Class    `json:"class"`
	SubCases  []Result `json:"subCases"`
}

// Env は、Run が使う環境です。
type Env struct {
	Getenv func(string) string
	Files  pkgfs.FS
	DirFS  func(string) fs.FS
	Stderr io.Writer
}

// Verify は、すべての期待値を記録と照合します。期待値に無い記録は Unexpected に挙げます。
func Verify(exp Expectations, records []Record, log TestLog) Report {
	rep := Report{
		BaseCommit: exp.BaseCommit, FixedVersions: exp.FixedVersions, TestsHealthy: log.Healthy(),
		Tracks: map[string]*Track{
			trackSQL:  {Counts: map[Class]int{}},
			trackCopy: {Counts: map[Class]int{}},
		},
		Unexpected: []string{},
	}
	byID := map[string]*Record{}
	for i := range records {
		byID[records[i].ID()] = &records[i]
	}
	for _, c := range exp.Cases {
		res := CaseResult{ID: c.ID, Criterion: c.Criterion, Track: c.Track, Class: ClassSatisfied}
		for _, s := range c.SubCases {
			id := c.ID + "/" + s.ID
			sub := Classify(s, byID[id], log)
			delete(byID, id)
			res.SubCases = append(res.SubCases, sub)
			res.Class = worse(res.Class, sub.Class)
		}
		rep.Cases = append(rep.Cases, res)
		rep.count(c.Track, res.Class)
	}
	for _, r := range records {
		if _, left := byID[r.ID()]; left {
			rep.Unexpected = append(rep.Unexpected, r.ID())
		}
	}
	return rep
}

// Complete は、試験が正常に終わり、予定外の記録も、採用を止める不成立・未検証も無いかを返します。
func (r Report) Complete() bool {
	return r.TestsHealthy && len(r.Unexpected) == 0 &&
		!r.Tracks[trackSQL].StopsAdoption && !r.Tracks[trackCopy].StopsAdoption
}

func (r Report) count(track string, class Class) {
	for name, t := range r.Tracks {
		if track != trackBoth && track != name {
			continue
		}
		t.Counts[class]++
		if class == ClassFailed || class == ClassUnverified {
			t.StopsAdoption = true
		}
	}
}

func containsSecret(texts [][]byte, secrets []string) bool {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		escaped, err := json.Marshal(s)
		if err != nil {
			return true
		}
		for _, text := range texts {
			if bytes.Contains(text, []byte(s)) || bytes.Contains(text, bytes.Trim(escaped, `"`)) {
				return true
			}
		}
	}
	return false
}

// Run は、期待値・試験のログ・記録のフォルダ・書き出し先を args で受け取り、終了コードを返します。
// 不成立や未検証があっても結果は書き出します。
func Run(args []string, env Env) int {
	if len(args) != runArgs {
		_, _ = fmt.Fprintln(env.Stderr, "usage: pgpocverify <expectations.json> <go-test.json> <raw-dir> <verified.json>")
		return ExitUsage
	}
	rep, sources, err := verifyFiles(args, env)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return ExitFailure
	}
	out, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return ExitFailure
	}
	secrets := []string{env.Getenv("DB_PASSWORD"), "postgres://", "postgresql://"}
	if containsSecret(append(sources, out), secrets) {
		_, _ = fmt.Fprintln(env.Stderr, "secret found in the records; nothing was written")
		return ExitSecret
	}
	if err := env.Files.WriteFile(args[3], out, recordPerm); err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return ExitFailure
	}
	summarize(env.Stderr, rep)
	if !rep.Complete() {
		return ExitIncomplete
	}
	return ExitOK
}

func verifyFiles(args []string, env Env) (Report, [][]byte, error) {
	b, err := env.Files.ReadFile(args[0])
	if err != nil {
		return Report{}, nil, xerrors.Wrap(err, "failed to read expectations")
	}
	exp, err := LoadExpectations(b)
	if err != nil {
		return Report{}, nil, err
	}
	raw, err := env.Files.ReadFile(args[1])
	if err != nil {
		return Report{}, nil, xerrors.Wrap(err, "failed to read test log")
	}
	records, sources, err := loadRecords(env.DirFS(args[2]))
	if err != nil {
		return Report{}, nil, err
	}
	rep := Verify(exp, records, ParseTestLog(raw))
	sum := sha256.Sum256(b)
	rep.ExpectationsSHA256 = hex.EncodeToString(sum[:])
	rep.Commit = env.Getenv("PGPOC_COMMIT")
	return rep, sources, nil
}

func summarize(w io.Writer, rep Report) {
	for _, name := range []string{trackSQL, trackCopy} {
		_, _ = fmt.Fprintf(w, "%s: %v stopsAdoption=%t\n", name, rep.Tracks[name].Counts, rep.Tracks[name].StopsAdoption)
	}
	_, _ = fmt.Fprintf(w, "testsHealthy=%t unexpected=%v\n", rep.TestsHealthy, rep.Unexpected)
	for _, c := range rep.Cases {
		for _, s := range c.SubCases {
			if len(s.Reasons) > 0 {
				_, _ = fmt.Fprintf(w, "%s/%s %s: %v\n", c.ID, s.SubCaseID, s.Class, s.Reasons)
			}
		}
	}
}

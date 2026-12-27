package pgverify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"runtime"
	"strings"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"
)

// Run の終了コードです。ExitIncomplete は Report.Complete が偽であることを、ExitSecret は秘匿の値を見つけて何も書かなかったことを表します。
const (
	ExitOK         = 0
	ExitFailure    = 1
	ExitIncomplete = 2
	ExitSecret     = 3
	ExitUsage      = 64

	runArgs = 4
)

// CaseTests は、親ケースごとの、受け持ちの試験の関数名です。
var CaseTests = map[string]string{
	"PG-A01": "TestPgPoCCrud",
	"PG-A02": "TestPgPoCAddFilter",
	"PG-C01": "TestPgPoCCopyPipeline",
	"PG-C02": "TestPgPoCCopyOutcome",
	"PG-C03": "TestPgPoCCopyError",
	"PG-C04": "TestPgPoCCopyOpenRows",
	"PG-I01": "TestPgPoCImageKeep",
	"PG-I02": "TestPgPoCImageCreate",
	"PG-K01": "TestPgPoCCartCreate",
	"PG-L01": "TestPgPoCLockOrder",
	"PG-L02": "TestPgPoCOutboxClaim",
	"PG-L03": "TestPgPoCNowait",
	"PG-L04": "TestPgPoCClaimTimeout",
	"PG-L05": "TestPgPoCOutboxHead",
	"PG-L06": "TestPgPoCPurchaseFeed",
	"PG-N01": "TestPgPoCCompileError",
	"PG-N02": "TestPgPoCDroppedColumn",
	"PG-N03": "TestPgPoCMissingWhere",
	"PG-N04": "TestPgPoCTypecheck",
	"PG-N05": "TestPgPoCForeignColumn",
	"PG-N06": "TestPgPoCTypecheckMisses",
	"PG-O01": "TestPgPoCObserver",
	"PG-Q01": "TestPgPoCSequence",
	"PG-R01": "TestPgPoCCopyFault",
	"PG-R02": "TestPgPoCCopyInterrupt",
	"PG-R03": "TestPgPoCCopyConcurrent",
	"PG-R04": "TestPgPoCHang",
	"PG-S01": "TestPgPoCIssueNone",
	"PG-S02": "TestPgPoCIssueSet",
	"PG-S03": "TestPgPoCIssuePairs",
	"PG-S04": "TestPgPoCIssueLength",
	"PG-T01": "TestPgPoCTypes",
	"PG-T02": "TestPgPoCArrays",
	"PG-T03": "TestPgPoCDefaults",
	"PG-T04": "TestPgPoCDBTime",
	"PG-T05": "TestPgPoCGenerated",
	"PG-Z01": "TestPgPoCZeroTake",
	"PG-Z02": "TestPgPoCZeroUpdate",
	"PG-Z03": "TestPgPoCZeroClaim",
	"PG-Z04": "TestPgPoCZeroGet",
	"PG-Z05": "TestPgPoCZeroComplete",
	"PG-Z06": "TestPgPoCZeroCurrent",
}

// Report は、照合の結果の全体です。Commit は変更の先頭を、TestedCommit は実際に動かした版を表します。
type Report struct {
	Commit             string            `json:"commit"`
	TestedCommit       string            `json:"testedCommit"`
	GoMaxProcs         int               `json:"goMaxProcs"`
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

// Env は、Run が使う環境です。Tests は CaseTests と同じ形で、無い親ケースの記録は未検証になります。
type Env struct {
	Getenv func(string) string
	Files  pkgfs.FS
	DirFS  func(string) fs.FS
	Stderr io.Writer
	Tests  map[string]string
}

// Verify は、すべての期待値を記録と照合します。tests の受け持ちと違う試験の記録と、
// ほかの記録と同じ試験の記録は、合っていても未検証にします。期待値に無い記録は Unexpected に挙げます。
func Verify(exp Expectations, records []Record, log TestLog, tests map[string]string) Report {
	rep := Report{
		BaseCommit: exp.BaseCommit, FixedVersions: exp.FixedVersions, TestsHealthy: log.Healthy(),
		Tracks: map[string]*Track{
			trackSQL:  {Counts: map[Class]int{}},
			trackCopy: {Counts: map[Class]int{}},
		},
		Unexpected: []string{},
	}
	byID, owners := map[string]*Record{}, map[string]int{}
	for i := range records {
		id := records[i].ID()
		if byID[id] != nil {
			rep.Unexpected = append(rep.Unexpected, id)
		}
		byID[id] = &records[i]
		owners[records[i].TestName]++
	}
	for _, c := range exp.Cases {
		res := CaseResult{ID: c.ID, Criterion: c.Criterion, Track: c.Track, Class: ClassSatisfied}
		for _, s := range c.SubCases {
			id := c.ID + "/" + s.ID
			rec := byID[id]
			sub := checkOwner(Classify(s, rec, log), rec, tests[c.ID])
			if rec != nil && owners[rec.TestName] > 1 {
				sub.Class = worse(sub.Class, ClassUnverified)
				sub.Reasons = append(sub.Reasons, "test shared with another record")
			}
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
	rep, sources, failed, err := verifyFiles(args, env)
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
	if containsSecret(append(sources, out, []byte(strings.Join(failed, "\n"))), secrets) {
		_, _ = fmt.Fprintln(env.Stderr, "secret found in the records; nothing was written")
		return ExitSecret
	}
	if err := env.Files.WriteFile(args[3], out, recordPerm); err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return ExitFailure
	}
	summarize(env.Stderr, rep, failed)
	if !rep.Complete() {
		return ExitIncomplete
	}
	return ExitOK
}

// verifyFiles は、照合の結果のほかに、秘匿の検査に掛ける本文と、失敗した試験の名前を返します。
func verifyFiles(args []string, env Env) (Report, [][]byte, []string, error) {
	b, err := env.Files.ReadFile(args[0])
	if err != nil {
		return Report{}, nil, nil, xerrors.Wrap(err, "failed to read expectations")
	}
	exp, err := LoadExpectations(b)
	if err != nil {
		return Report{}, nil, nil, err
	}
	raw, err := env.Files.ReadFile(args[1])
	if err != nil {
		return Report{}, nil, nil, xerrors.Wrap(err, "failed to read test log")
	}
	records, sources, err := loadRecords(env.DirFS(args[2]))
	if err != nil {
		return Report{}, nil, nil, err
	}
	log := ParseTestLog(raw)
	rep := Verify(exp, records, log, env.Tests)
	sum := sha256.Sum256(b)
	rep.ExpectationsSHA256 = hex.EncodeToString(sum[:])
	rep.Commit, rep.TestedCommit = env.Getenv("PGPOC_COMMIT"), env.Getenv("PGPOC_TESTED_COMMIT")
	rep.GoMaxProcs = runtime.GOMAXPROCS(0)
	for _, r := range records {
		decoded, err := json.Marshal(r)
		if err != nil {
			return Report{}, nil, nil, xerrors.Wrap(err, "failed to normalize a record")
		}
		sources = append(sources, decoded)
	}
	return rep, sources, log.failed(), nil
}

func summarize(w io.Writer, rep Report, failed []string) {
	for _, name := range failed {
		_, _ = fmt.Fprintln(w, "FAIL", name)
	}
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

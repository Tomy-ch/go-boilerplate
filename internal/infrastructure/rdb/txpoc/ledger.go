package txpoc

import (
	"bufio"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const systemCQRSArea = "system_cqrs"

var namedQueryPattern = regexp.MustCompile(`^-- name: (\S+) (:\S+)`)

// LedgerEntry は、移行台帳の 1 行（名前付き SQL 1 件）です。
type LedgerEntry struct {
	File     string `json:"file"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Area     string `json:"area"`
	Category string `json:"category"`
}

// LedgerKey は、台帳の照合のキーです。
type LedgerKey struct {
	File string
	Name string
}

// LedgerDiff は、台帳と再抽出した SQL の差分です。Missing は再抽出にあって台帳に無い行、Extra は台帳にあって
// 再抽出に無い行、Duplicates はどちらかの側で重複したキー、Mismatched はキーは一致するが種別や区分が違う行です。
type LedgerDiff struct {
	Missing    []LedgerKey
	Extra      []LedgerKey
	Duplicates []LedgerKey
	Mismatched []LedgerKey
}

// Empty は、差分が 1 件も無いかを返します。
func (d LedgerDiff) Empty() bool {
	return len(d.Missing) == 0 && len(d.Extra) == 0 && len(d.Duplicates) == 0 && len(d.Mismatched) == 0
}

// ExtractNamedQueries は、fsys の下の .sql から名前付き SQL を抜き出します。File は prefix を付けた経路で、
// system_cqrs の下は M2、それ以外は M1 に区分します。
func ExtractNamedQueries(fsys fs.FS, prefix string) ([]LedgerEntry, error) {
	var entries []LedgerEntry
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || path.Ext(p) != ".sql" {
			return nil
		}
		found, err := extractFile(fsys, p, path.Join(prefix, p))
		if err != nil {
			return err
		}
		entries = append(entries, found...)
		return nil
	})
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to extract named queries")
	}
	return entries, nil
}

func extractFile(fsys fs.FS, p, display string) ([]LedgerEntry, error) {
	f, err := fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	area, _, _ := strings.Cut(p, "/")
	category := "M1"
	if area == systemCQRSArea {
		category = "M2"
	}

	var entries []LedgerEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		m := namedQueryPattern.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		entries = append(entries, LedgerEntry{File: display, Name: m[1], Kind: m[2], Area: area, Category: category})
	}
	return entries, sc.Err()
}

// CompareLedger は、台帳と再抽出した SQL を (File, Name) で双方向に照合します。
func CompareLedger(ledger, extracted []LedgerEntry) LedgerDiff {
	var diff LedgerDiff
	want := map[LedgerKey]LedgerEntry{}
	for _, e := range ledger {
		k := LedgerKey{File: e.File, Name: e.Name}
		if _, dup := want[k]; dup {
			diff.Duplicates = append(diff.Duplicates, k)
			continue
		}
		want[k] = e
	}
	seen := map[LedgerKey]bool{}
	for _, e := range extracted {
		k := LedgerKey{File: e.File, Name: e.Name}
		if seen[k] {
			diff.Duplicates = append(diff.Duplicates, k)
			continue
		}
		seen[k] = true
		w, ok := want[k]
		if !ok {
			diff.Missing = append(diff.Missing, k)
			continue
		}
		if w != e {
			diff.Mismatched = append(diff.Mismatched, k)
		}
	}
	for _, e := range ledger {
		k := LedgerKey{File: e.File, Name: e.Name}
		if !seen[k] {
			diff.Extra = append(diff.Extra, k)
		}
	}
	return diff
}

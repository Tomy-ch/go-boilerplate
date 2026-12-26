package main

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	manifestFile = "docs/portal/manifest.yaml"
	guidesDir    = "guides"
	guidesRoot   = "docs/portal/" + guidesDir
)

var (
	errNoEntries = xerrors.New(manifestFile + " に複製する文書が 0 件です（文書を複製しないなら、" +
		"make のターゲットからこの生成を外してください）")
	errDuplicateDestination = xerrors.New("dst がほかの文書と衝突しています")
	errOutsideOutput        = xerrors.New("dst が出力ディレクトリ（" + guidesRoot + "）の外を指しています")
	errOutsideRepository    = xerrors.New("src がリポジトリの外を指しています")
	errMissingSources       = xerrors.New("manifest が参照する src のファイルが見つかりません（manifest の陳腐化を解消してください）")
)

// generateGuides は、manifest に書かれた文書を guides へ複製する。
// 複製できない対が 1 つでもあれば、出力ディレクトリに触れる前に止まる。
func (t tool) generateGuides() error {
	entries, err := t.loadCopyEntries()
	if err != nil {
		return err
	}

	published := filepath.Join(t.docsDir(), portalDir, guidesDir)

	if err := printf(t.stdout, "🧹 Cleaning output directory...\n"); err != nil {
		return err
	}
	if err := os.RemoveAll(t.path(published)); err != nil {
		return xerrors.Wrap(err, "remove "+published)
	}

	if err := printf(t.stdout, "🚀 Generating docs from manifest...\n"); err != nil {
		return err
	}
	for _, entry := range entries {
		if err := t.copyDocument(entry, published); err != nil {
			return err
		}
	}

	return printf(t.stdout, "✅ %d 件を %s へ複製しました\n", len(entries), published)
}

// loadCopyEntries は、manifest を読み、すべて複製できると確かめた対を返す。
func (t tool) loadCopyEntries() ([]copyEntry, error) {
	body, err := t.read(manifestFile)
	if err != nil {
		return nil, err
	}

	parsed, err := parseManifest(body)
	if err != nil {
		return nil, err
	}

	entries, err := copyEntries(parsed)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errNoEntries
	}

	if err := checkEntries(entries); err != nil {
		return nil, err
	}

	missing, err := t.missingSources(entries)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		if err := printf(t.stderr, "見つからない src:\n%s\n", formatSources(missing)); err != nil {
			return nil, err
		}

		return nil, errMissingSources
	}

	return entries, nil
}

func (t tool) copyDocument(entry copyEntry, published string) error {
	body, err := t.read(entry.src)
	if err != nil {
		return err
	}

	destination := filepath.Join(published, strings.TrimPrefix(path.Clean(entry.dst), guidesRoot))
	if err := os.MkdirAll(t.path(filepath.Dir(destination)), dirPerm); err != nil { //nolint:gosec // G301: 公開する文書なので誰でも読める権限で作る
		return xerrors.Wrap(err, "create the directory of "+destination)
	}
	if err := t.write(destination, body); err != nil {
		return err
	}

	return printf(t.stdout, "✔ [%s] %s -> %s\n", entry.section, entry.src, destination)
}

func (t tool) missingSources(entries []copyEntry) ([]copyEntry, error) {
	var missing []copyEntry

	for _, entry := range entries {
		found, err := t.isFile(entry.src)
		if err != nil {
			return nil, err
		}
		if !found {
			missing = append(missing, entry)
		}
	}

	return missing, nil
}

// isFile は name がファイルかを返す。無いときとフォルダのときは false を返す。
func (t tool) isFile(name string) (bool, error) {
	info, err := os.Stat(t.path(name))
	if err == nil {
		return info.Mode().IsRegular(), nil
	}
	if xerrors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, xerrors.Wrap(err, "stat "+name)
}

// checkEntries は、複製先の重なりと、リポジトリや出力ディレクトリの外を指すパスを拒む。
func checkEntries(entries []copyEntry) error {
	owners := make(map[string]copyEntry, len(entries))

	for _, entry := range entries {
		dst := path.Clean(entry.dst)

		if owner, taken := owners[dst]; taken {
			return xerrors.Wrap(
				errDuplicateDestination, "["+entry.section+"] "+entry.dst+"（先に使っているのは ["+owner.section+"] の "+owner.src+"）",
			)
		}
		owners[dst] = entry

		if !strings.HasPrefix(dst, guidesRoot+"/") {
			return xerrors.Wrap(errOutsideOutput, "["+entry.section+"] "+entry.dst)
		}
		if !filepath.IsLocal(entry.src) || path.Clean(entry.src) == "." {
			return xerrors.Wrap(errOutsideRepository, "["+entry.section+"] "+entry.src)
		}
	}

	return nil
}

func formatSources(entries []copyEntry) string {
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, "  - ["+entry.section+"] "+entry.src)
	}

	return strings.Join(lines, "\n")
}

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
	errNestedDestination    = xerrors.New("dst がほかの文書を置くフォルダになっています")
	errOutsideRepository    = xerrors.New("src がリポジトリの外を指しています")
	errMissingSources       = xerrors.New("manifest が参照する src のファイルが見つかりません（manifest の陳腐化を解消してください）")
)

// generateGuides は、manifest に書かれた文書を guides へ複製する。
// 複製元をすべて読み終えてから出力ディレクトリを消すので、読めない複製元があっても、前の出力は残る。
func (t tool) generateGuides() error {
	entries, err := t.loadCopyEntries()
	if err != nil {
		return err
	}

	bodies, err := t.readSources(entries)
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
	for i, entry := range entries {
		if err := t.copyDocument(entry, bodies[i], published); err != nil {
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

// copyDocument は、entry の複製元の中身 body を、published の下の複製先へ書く。
func (t tool) copyDocument(entry copyEntry, body []byte, published string) error {
	destination := filepath.Join(published, strings.TrimPrefix(path.Clean(entry.dst), guidesRoot))
	if err := os.MkdirAll(t.path(filepath.Dir(destination)), dirPerm); err != nil { //nolint:gosec // Pages が配るファイルなので、誰でも読める権限が要る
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

// readSources は、複製元の中身を entries と同じ順で返す。
func (t tool) readSources(entries []copyEntry) ([][]byte, error) {
	bodies := make([][]byte, 0, len(entries))

	for _, entry := range entries {
		body, err := t.readSource(entry.src)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, body)
	}

	return bodies, nil
}

// readSource は name を読む。リポジトリの外を指すシンボリックリンクと、絶対パスで書かれたシンボリックリンクは、
// 辿らずにエラーを返す。
func (t tool) readSource(name string) ([]byte, error) {
	root, err := t.openRoot()
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	body, err := root.ReadFile(name)
	if err != nil {
		return nil, xerrors.Wrap(err, "read "+name)
	}

	return body, nil
}

func (t tool) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(t.root)
	if err != nil {
		return nil, xerrors.Wrap(err, "open the repository root")
	}

	return root, nil
}

// isFile は name がファイルかを返す。無いときとフォルダのときは false を返す。
// リポジトリの外を指すシンボリックリンクと、絶対パスで書かれたシンボリックリンクは、辿らずにエラーを返す。
func (t tool) isFile(name string) (bool, error) {
	root, err := t.openRoot()
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()

	info, err := root.Stat(name)
	if err == nil {
		return info.Mode().IsRegular(), nil
	}
	if xerrors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, xerrors.Wrap(err, "stat "+name)
}

// checkEntries は、複製先の重なりと、リポジトリや出力ディレクトリの外を指すパスを拒む。
// 大文字と小文字だけが違う複製先は、区別しないファイルシステムで上書きになるので、重なりとして扱う。
func checkEntries(entries []copyEntry) error {
	owners := make(map[string]copyEntry, len(entries))

	for _, entry := range entries {
		dst := path.Clean(entry.dst)

		if owner, taken := owners[strings.ToLower(dst)]; taken {
			return xerrors.Wrap(
				errDuplicateDestination, "["+entry.section+"] "+entry.dst+"（先に使っているのは ["+owner.section+"] の "+owner.src+"）",
			)
		}
		owners[strings.ToLower(dst)] = entry

		if !strings.HasPrefix(dst, guidesRoot+"/") {
			return xerrors.Wrap(errOutsideOutput, "["+entry.section+"] "+entry.dst)
		}
		if !filepath.IsLocal(entry.src) || path.Clean(entry.src) == "." {
			return xerrors.Wrap(errOutsideRepository, "["+entry.section+"] "+entry.src)
		}
	}

	return checkNesting(entries, owners)
}

// checkNesting は、owners にある複製先の下へ、別の文書を複製する対を拒む。owners のキーは小文字の複製先。
func checkNesting(entries []copyEntry, owners map[string]copyEntry) error {
	for _, entry := range entries {
		for parent := path.Dir(strings.ToLower(path.Clean(entry.dst))); parent != guidesRoot; parent = path.Dir(parent) {
			if owner, taken := owners[parent]; taken {
				return xerrors.Wrap(
					errNestedDestination, "["+owner.section+"] "+owner.dst+"（下に置くのは ["+entry.section+"] の "+entry.dst+"）",
				)
			}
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

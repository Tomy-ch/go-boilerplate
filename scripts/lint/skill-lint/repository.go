package main

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
)

var (
	excludedDirectories = []string{".git", "node_modules", "vendor", "tmp"}
	deniedRoots         = []string{"tmp", ".git"}

	nonPathPattern  = regexp.MustCompile(`[\s\v\p{Z}\x{FEFF}$\\#?!"'()|` + "`" + `:;@]`)
	goSymbolPattern = regexp.MustCompile(`^(.*)\.[A-Z][A-Za-z0-9_]*$`)
)

type repository struct {
	files       fs.FS
	entries     []string
	baseNames   map[string]bool
	rootEntries map[string]bool
	makeTargets *makeTargetIndex
}

func openRepository(files fs.FS) (*repository, error) {
	repo := &repository{files: files, baseNames: map[string]bool{}, rootEntries: map[string]bool{}}

	if err := repo.indexEntries(); err != nil {
		return nil, err
	}

	sources, err := repo.makefileSources()
	if err != nil {
		return nil, err
	}

	repo.makeTargets = newMakeTargetIndex(sources)

	return repo, nil
}

func (r *repository) indexEntries() error {
	err := fs.WalkDir(r.files, ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if file == "." {
			return nil
		}

		r.entries = append(r.entries, file)
		r.baseNames[entry.Name()] = true

		if !strings.Contains(file, "/") && !slices.Contains(deniedRoots, file) {
			r.rootEntries[file] = true
		}

		if entry.IsDir() && slices.Contains(excludedDirectories, entry.Name()) {
			return fs.SkipDir
		}

		return nil
	})

	return xerrors.Wrap(err, "failed to index entries")
}

func (r *repository) makefileSources() ([]string, error) {
	var sources []string

	fragments, err := r.filesUnder(".makefiles", ".mk", func(string) bool { return false })
	if err != nil {
		return nil, err
	}

	roots := slices.DeleteFunc(slices.Clone(r.entries), func(entry string) bool { return !isRootMakefile(entry) })

	for _, file := range slices.Concat(fragments, roots) {
		content, err := r.read(file)
		if err != nil {
			return nil, err
		}

		sources = append(sources, content)
	}

	return sources, nil
}

func isRootMakefile(file string) bool {
	return file == "makefile" || file == "Makefile" || file == "GNUmakefile"
}

func (r *repository) read(file string) (string, error) {
	content, err := fs.ReadFile(r.files, file)

	return string(content), xerrors.Wrap(err, "failed to read file")
}

func (r *repository) readIfPresent(file string) (*string, error) {
	_, present, err := r.stat(file)
	if err != nil {
		return nil, err
	}

	if !present {
		return nil, nil //nolint:nilnil // 「無い」は検査が判定する値であり、失敗ではない
	}

	content, err := r.read(file)
	if err != nil {
		return nil, err
	}

	return &content, nil
}

func (r *repository) stat(file string) (info fs.FileInfo, present bool, err error) {
	info, err = fs.Stat(r.files, file)
	if err == nil {
		return info, true, nil
	}

	absent := func(target error) bool { return xerrors.Is(err, target) }
	if slices.ContainsFunc([]error{fs.ErrNotExist, syscall.ENOTDIR, syscall.ELOOP}, absent) {
		return nil, false, nil
	}

	return nil, false, xerrors.Wrap(err, "failed to stat")
}

func (r *repository) exists(file string) bool {
	info, err := fs.Stat(r.files, path.Clean(file))

	return err == nil && (info.IsDir() || !strings.HasSuffix(file, "/"))
}

func (r *repository) isFile(file string) (bool, error) {
	info, present, err := r.stat(file)

	return present && !info.IsDir(), err
}

func (r *repository) list(dir string, accept func(fs.DirEntry) bool) ([]string, error) {
	_, present, err := r.stat(dir)
	if err != nil || !present {
		return nil, err
	}

	entries, err := fs.ReadDir(r.files, dir)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read directory")
	}

	var names []string

	for _, entry := range entries {
		if accept(entry) {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

func (r *repository) markdown(root string) ([]string, error) {
	return r.filesUnder(root, ".md", func(dir string) bool {
		return slices.Contains(excludedDirectories, path.Base(dir)) || isExternalSkillPath(dir)
	})
}

func (r *repository) filesUnder(root, suffix string, skips func(string) bool) ([]string, error) {
	_, present, err := r.stat(root)
	if err != nil || !present {
		return nil, err
	}

	if _, err := fs.ReadDir(r.files, root); err != nil {
		return nil, xerrors.Wrap(err, "failed to read directory")
	}

	var files []string

	err = fs.WalkDir(r.files, root, func(file string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && skips(file):
			return fs.SkipDir
		case !entry.IsDir() && strings.HasSuffix(file, suffix):
			files = append(files, file)
		}

		return nil
	})

	return files, xerrors.Wrap(err, "failed to walk directory")
}

func isExternalSkillPath(candidate string) bool {
	candidate = strings.TrimRight(candidate, "/")

	return slices.ContainsFunc(externalSkills, func(skill declaredSkill) bool {
		return slices.ContainsFunc([]string{claudeSkills, codexSkills}, func(root string) bool {
			skillDir := path.Join(root, skill.name)

			return candidate == skillDir || strings.HasPrefix(candidate, skillDir+"/")
		})
	})
}

func (r *repository) makeTargetExists(target string) bool { return r.makeTargets.exists(target) }

func (r *repository) configFileExists(name string) bool { return r.baseNames[name] }

func (r *repository) repoPathExists(candidate, fromDir string) bool {
	return isExternalSkillPath(candidate) || slices.ContainsFunc(expandBraces(candidate), func(text string) bool {
		if !hasWildcard(text) {
			return r.existsFromEither(text, fromDir)
		}

		if slices.ContainsFunc(r.entries, placeholderPattern(text, withinSegment).MatchString) {
			return true
		}

		parent, ok := literalParentDir(text)

		return ok && r.existsFromEither(parent, fromDir)
	})
}

func (r *repository) existsFromEither(file, fromDir string) bool {
	return r.exists(file) || r.exists(fromDir+"/"+file)
}

func (r *repository) asRepoPath(span string) (string, bool) {
	text := strings.TrimPrefix(trimSpace(span), "./")
	if !strings.Contains(text, "/") || nonPathPattern.MatchString(text) || strings.Contains(text, "...") {
		return "", false
	}

	text, isDirectory := strings.CutSuffix(text, "/")
	root, _, _ := strings.Cut(text, "/")

	if !r.rootEntries[root] || !isDirectory && !strings.Contains(path.Base(text), ".") {
		return "", false
	}

	if symbol := goSymbolPattern.FindStringSubmatch(text); symbol != nil && r.exists(symbol[1]) {
		return "", false
	}

	return text, true
}

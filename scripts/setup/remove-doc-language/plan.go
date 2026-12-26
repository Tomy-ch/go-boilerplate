package main

import (
	"maps"
	"path"
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/markers"
	"go-boilerplate/scripts/setup/lib/space"
)

const (
	// pairMarker は、対訳が在るときだけ意味のある記述の印。両方の言語を残すなら、中身を残す。
	pairMarker = "doc-pair"
	// toolMarker は、このツールが在るときだけ意味のある記述の印。どの選択でも、中身ごと落とす。
	toolMarker = "lang-choice"
)

var (
	// markedExtensions は、Markdown のほかに、印か対訳への言及を持ち得るファイルの拡張子。
	markedExtensions = []string{".ts", ".tsx", ".go", ".yaml", ".yml", ".toml", ".mk"}
	// markedFiles は、拡張子では拾えない対象。消えたパスを指したまま残っても、検査が失敗しないものを含む。
	markedFiles = []string{
		".github/settings/checks.json",
		".gitignore",
		".gitleaksignore",
		".graphifyignore",
		"sonar-project.properties",
	}
)

// contents は、走査するファイルの本文。キーは、リポジトリの直下からのパス。
type contents map[string]string

// operation は、1 ファイル分の変更。remove を消してから、write に content を書く。どちらかは空のことがある。
type operation struct {
	remove  string
	write   string
	content string
}

// foldRules は、片方の言語へ畳むときの宣言。
type foldRules struct {
	// removed は、フォルダかファイルごと消えるパス。畳む対象から外す。
	removed      []string
	replacements []replacement
	declared     []string
	// allowed は、畳んだ後も残してよい、対訳に触れた行。前後の空白を除いて比べる。
	allowed []string
}

// foldPlan は、畳む計画。unresolved か stale が在れば、書き込んではならない。
type foldPlan struct {
	operations []operation
	unresolved []prose
	stale      []replacement
}

// paths は、変わるパスを返す。
func (o operation) paths() []string {
	return slices.DeleteFunc([]string{o.remove, o.write}, func(file string) bool { return file == "" })
}

// resolve は、replacements を当ててから marker の印を中身ごと落とした本文を返す。
// 差し替えの文字列は印の外の本文に合わせてあるので、印より先に当てる。
func (c contents) resolve(replacements []replacement, marker string) (contents, error) {
	byFile := map[string][]replacement{}
	for _, declared := range replacements {
		byFile[declared.file] = append(byFile[declared.file], declared)
	}

	resolved := make(contents, len(c))

	for file, content := range c {
		for _, declared := range byFile[file] {
			content = strings.ReplaceAll(content, declared.from, declared.to)
		}

		stripped, err := markers.Strip(content, marker)
		if err != nil {
			return nil, err
		}

		resolved[file] = stripped.Content
	}

	return resolved, nil
}

// stale は、本文に当たらない差し替えの宣言を返す。
func (c contents) stale(replacements []replacement) []replacement {
	var missed []replacement

	for _, declared := range replacements {
		if !strings.Contains(c[declared.file], declared.from) {
			missed = append(missed, declared)
		}
	}

	return missed
}

// changedFrom は、original から変わったファイルを書く計画を、パスの順で返す。
func (c contents) changedFrom(original contents) []operation {
	var operations []operation

	for _, file := range c.files() {
		if c[file] != original[file] {
			operations = append(operations, operation{write: file, content: c[file]})
		}
	}

	return operations
}

func (c contents) files() []string {
	return slices.Sorted(maps.Keys(c))
}

// without は、prefixes のフォルダかファイルを除いた本文を返す。
func (c contents) without(prefixes []string) contents {
	rest := maps.Clone(c)
	maps.DeleteFunc(rest, func(file, _ string) bool { return isUnder(file, prefixes) })

	return rest
}

// planFold は、mode の言語だけを残す計画を作る。
func planFold(mode language, source contents, rules foldRules) (foldPlan, error) {
	applicable := slices.DeleteFunc(slices.Clone(rules.replacements), func(declared replacement) bool {
		return declared.mode != anyLanguage && declared.mode != mode
	})

	remaining := source.without(rules.removed)

	kept := remaining
	if mode == english {
		kept = remaining.without(translationsIn(remaining.files()))
	}

	resolved, err := kept.resolve(applicable, pairMarker)
	if err != nil {
		return foldPlan{}, err
	}

	fold := foldToEnglish
	if mode == japanese {
		fold = foldToJapanese
	}

	operations, unresolved := fold(remaining, resolved, rules.declared)

	for _, file := range resolved.files() {
		if !isMarkedNonMarkdown(file) {
			continue
		}

		if resolved[file] != remaining[file] {
			operations = append(operations, operation{write: file, content: resolved[file]})
		}

		unresolved = append(unresolved, translationMentions(file, resolved[file])...)
	}

	return foldPlan{
		operations: operations,
		unresolved: slices.DeleteFunc(unresolved, func(found prose) bool { return slices.Contains(rules.allowed, space.Trim(found.text)) }),
		stale:      source.stale(rules.replacements),
	}, nil
}

// planKeepBoth は、両方の言語を残す計画を作る。対訳の印だけを落とし、中身は残す。
func planKeepBoth(source contents) ([]operation, error) {
	kept := maps.Clone(source)

	for file, content := range source {
		if !strings.Contains(content, pairMarker+":") {
			continue
		}

		result, err := markers.Keep(content, pairMarker)
		if err != nil {
			return nil, err
		}

		kept[file] = result.Content
	}

	return kept.changedFrom(source), nil
}

// foldToEnglish は、対訳を消し、残る正本から対訳への参照を落とす。
func foldToEnglish(original, resolved contents, declared []string) ([]operation, []prose) {
	var (
		operations []operation
		unresolved []prose
	)

	translations := translationsIn(original.files())
	for _, file := range translations {
		operations = append(operations, operation{remove: file})
	}

	for _, file := range resolved.files() {
		if !isScanTarget(file) || slices.Contains(translations, file) {
			continue
		}

		content, found := redactor{
			file:     file,
			removed:  pointsInto(file, translations),
			declared: declared,
			vanished: namesAnyTranslation,
		}.redact(resolved[file])

		unresolved = append(unresolved, found...)

		if content != original[file] {
			operations = append(operations, operation{write: file, content: content})
		}
	}

	return operations, unresolved
}

// foldToJapanese は、対訳を正本の名前に変え、対訳の名前への参照を正本の名前に直す。
func foldToJapanese(original, resolved contents, declared []string) ([]operation, []prose) {
	var (
		operations []operation
		unresolved []prose
	)

	paired := map[string]bool{}

	for _, translation := range translationsIn(resolved.files()) {
		canonical := canonicalOf(translation)
		paired[translation], paired[canonical] = true, true

		content := transplantFrontmatter(resolved[canonical], resolved[translation])
		content, found := redactor{
			file:     canonical,
			removed:  pointsInto(translation, []string{canonical}),
			declared: declared,
			vanished: describesAPair,
		}.redact(stripLeadingTranslationNote(content, path.Base(canonical)))

		unresolved = append(unresolved, found...)
		// 名前は最後に直す。先に直すと、対訳への言及と自分自身への参照を見分けられない。
		operations = append(operations, operation{remove: translation, write: canonical, content: rewriteTranslationLinks(content)})
	}

	for _, file := range resolved.files() {
		if !isScanTarget(file) || paired[file] {
			continue
		}

		content, found := redactor{file: file, removed: noTarget, declared: declared, vanished: describesAPair}.redact(resolved[file])
		unresolved = append(unresolved, found...)

		if content = rewriteTranslationLinks(content); content != original[file] {
			operations = append(operations, operation{write: file, content: content})
		}
	}

	return operations, unresolved
}

// translationMentions は、対訳の名前に触れている行を返す。
func translationMentions(file, content string) []prose {
	var found []prose

	for i, line := range strings.Split(content, "\n") {
		if namesAnyTranslation(line) {
			found = append(found, prose{file: file, line: i + 1, text: line})
		}
	}

	return found
}

// isTarget は、file が、印か対訳への言及を探す対象かを返す。
func isTarget(file string) bool {
	return isScanTarget(file) || isMarkedNonMarkdown(file)
}

func isMarkedNonMarkdown(file string) bool {
	if isExcluded(file) {
		return false
	}

	return slices.Contains(markedFiles, file) ||
		slices.ContainsFunc(markedExtensions, func(extension string) bool { return strings.HasSuffix(file, extension) })
}

// isUnder は、file が prefixes のどれかと同じか、その中に在るかを返す。
func isUnder(file string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool {
		return file == prefix || strings.HasPrefix(file, prefix+"/")
	})
}

// pointsInto は、file に書かれた参照が removed のどれかを指すかを答える関数を返す。
func pointsInto(file string, removed []string) func(target string) bool {
	return func(target string) bool {
		return slices.Contains(removed, resolveTarget(target, path.Dir(file)))
	}
}

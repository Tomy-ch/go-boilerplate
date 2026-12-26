package main

import (
	"bytes"
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	languageEnglish  = "en"
	languageJapanese = "ja"
	languageAll      = "all"

	japaneseSuffix = ".ja.md" // doc-pair:line
	markdownSuffix = ".md"
	htmlSuffix     = ".html"

	// rootSectionID は、docs/ 直下の Markdown をまとめる section。
	rootSectionID = "architecture"
	specSection   = "spec"

	portalTitle    = "go-boilerplate Documentation"
	portalSubtitle = "This document portal provides access to the repository implementation, test results, E-R diagrams, and more."
)

var (
	errNoDocuments = xerrors.New("目次に載せる文書が 0 件です（" + manifestFile + " の meta.groups に、文書のある section を書いてください）")

	wordStart    = regexp.MustCompile(`\b\w`)
	nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)
)

// pageLanguage は、目次を 1 つの言語だけで作るときの、その言語。空なら指定が無い。
type pageLanguage string

// UnmarshalJSON は、書かれた値が en でも ja でもないときと、2 回目の値のときに errInvalidLanguage を返す。
func (l *pageLanguage) UnmarshalJSON(body []byte) error {
	var name string
	if json.Unmarshal(body, &name) != nil || *l != "" || !slices.Contains([]string{languageEnglish, languageJapanese}, name) {
		return xerrors.Wrap(errInvalidLanguage, string(body))
	}
	*l = pageLanguage(name)

	return nil
}

// navigation は docs.json の中身。
type navigation struct {
	Language       pageLanguage    `json:"language,omitempty"`
	Title          string          `json:"title"`
	Subtitle       string          `json:"subtitle"`
	Groups         []docGroup      `json:"groups"`
	ReferenceLinks []referenceLink `json:"referenceLinks"`
}

type docGroup struct {
	Title    string       `json:"title"`
	Slug     string       `json:"slug"`
	Sections []docSection `json:"sections"`
}

type docSection struct {
	ID        string        `json:"id"`
	Slug      string        `json:"slug"`
	Title     string        `json:"title"`
	Items     []docItem     `json:"items"`
	Subgroups []docSubgroup `json:"subgroups,omitempty"`
}

type docSubgroup struct {
	Title string    `json:"title"`
	Items []docItem `json:"items"`
}

// docItem は文書 1 つ。Lang が空なら、言語を問わず載せる。
type docItem struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Lang    string `json:"lang,omitempty"`
	Source  string `json:"source"`
	GuideID string `json:"guideId"`
}

type referenceLink struct {
	SectionID string `json:"sectionId"`
	Title     string `json:"title"`
	Path      string `json:"path"`
	Source    string `json:"source"`
}

// sectionSource は、section へ積む項目のひとかたまり。同じ id のものは 1 つの section へまとまる。
type sectionSource struct {
	id            string
	fallbackTitle string
	items         []docItem
}

// navigationBuilder は、目次を組み立てる途中の状態を持つ。
type navigationBuilder struct {
	meta     portalMeta
	sections []*docSection
	placed   map[string]bool
	warnings []string
}

// generateNavigation は、docs/ の走査結果と manifest の meta から docs.json を作る。
// manifest が無ければ、見つけたものをすべて未配置として載せる。
func (t tool) generateNavigation() error {
	portal := filepath.Join(t.docsDir(), portalDir)

	parsed, err := t.loadManifest(filepath.Join(portal, filepath.Base(manifestFile)))
	if err != nil {
		return err
	}

	docs, err := t.discover()
	if err != nil {
		return err
	}

	nav, warnings, err := buildNavigation(parsed, docs)
	if err != nil {
		return err
	}

	for _, warning := range warnings {
		if err := printf(t.stderr, "⚠ %s\n", warning); err != nil {
			return err
		}
	}
	if !hasVisibleItems(nav) {
		return errNoDocuments
	}

	body, err := encodeNavigation(nav)
	if err != nil {
		return err
	}

	output := filepath.Join(portal, navigationFile)
	if err := t.write(output, body); err != nil {
		return err
	}

	return printf(t.stdout, "✅ %s を生成しました（group %d 件）\n", output, len(nav.Groups))
}

func (t tool) loadManifest(name string) (manifest, error) {
	found, err := t.exists(name)
	if err != nil || !found {
		return manifest{}, err
	}

	body, err := t.read(name)
	if err != nil {
		return manifest{}, err
	}

	return parseManifest(body)
}

func encodeNavigation(nav navigation) ([]byte, error) {
	var body bytes.Buffer

	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(nav); err != nil {
		return nil, xerrors.Wrap(err, "encode "+navigationFile)
	}

	return body.Bytes(), nil
}

// buildNavigation は、manifest と docs/ の走査結果から目次を組み立てる。
//
// 実在しない section id などの記述の誤りは、エラーにせず警告として返す。目次の一部が欠けるだけで
// 生成は成り立ち、止めるとポータル全体が出なくなる。
func buildNavigation(source manifest, docs discoveredDocs) (navigation, []string, error) {
	meta, err := parseMeta(source.meta)
	if err != nil {
		return navigation{}, nil, err
	}

	b := &navigationBuilder{meta: meta, placed: map[string]bool{}}
	for _, section := range slices.Concat(
		manifestSections(source.sections),
		directorySections(docs.directories, meta.sectionTitles),
		rootSection(docs.rootFiles),
	) {
		b.add(section)
	}
	for _, section := range b.sections {
		slices.SortStableFunc(section.Items, compareItems)
	}

	b.applySubgroups()
	groups := append(b.groups(), b.unlistedGroup()...)

	return navigation{
		Language:       pageLanguage(meta.language),
		Title:          portalTitle,
		Subtitle:       portalSubtitle,
		Groups:         groups,
		ReferenceLinks: b.referenceLinks(),
	}, b.warnings, nil
}

func (b *navigationBuilder) warn(message string) {
	b.warnings = append(b.warnings, message)
}

// find は id の section を返す。無ければ nil を返す。
func (b *navigationBuilder) find(id string) *docSection {
	for _, section := range b.sections {
		if section.ID == id {
			return section
		}
	}

	return nil
}

// add は source の項目を section へ積む。同じ path の項目は 2 つ目から捨てて警告する。
func (b *navigationBuilder) add(source sectionSource) {
	section := b.find(source.id)
	if section == nil {
		title, declared := b.meta.sectionTitles[source.id]
		if !declared {
			title = source.fallbackTitle
		}
		section = &docSection{ID: source.id, Slug: slugify(source.id), Title: title, Items: []docItem{}}
		b.sections = append(b.sections, section)
	}

	for _, item := range source.items {
		if slices.ContainsFunc(section.Items, func(added docItem) bool { return added.Path == item.Path }) {
			b.warn(`重複 item をスキップ: section="` + section.ID + `" path="` + item.Path + `"`)

			continue
		}
		section.Items = append(section.Items, item)
	}
}

func (b *navigationBuilder) applySubgroups() {
	for _, config := range b.meta.subgroups {
		section := b.find(config.sectionID)
		if section == nil {
			b.warn(`meta.subgroups: section id "` + config.sectionID + `" は存在しないので無視します`)

			continue
		}
		section.Subgroups = b.resolveSubgroups(section, config.subgroups)
	}
}

// resolveSubgroups は、section の項目を小見出しへ割り当てる。
// どこにも入らなかった項目は、登録漏れで表示から消えないよう末尾の Other へ寄せる。
func (b *navigationBuilder) resolveSubgroups(section *docSection, configs []titledList) []docSubgroup {
	var subgroups []docSubgroup

	placed := map[string]bool{}
	for _, config := range configs {
		var items []docItem
		for _, guideID := range config.ids {
			matched := itemsOf(section.Items, guideID)
			if len(matched) == 0 {
				b.warn("meta.subgroups[" + section.ID + "][" + config.title + `]: guide id "` + guideID + `" は存在しないので無視します`)

				continue
			}
			placed[guideID] = true
			items = append(items, matched...)
		}
		if len(items) > 0 {
			subgroups = append(subgroups, docSubgroup{Title: config.title, Items: items})
		}
	}

	var others []docItem
	for _, item := range section.Items {
		if !placed[item.GuideID] {
			others = append(others, item)
		}
	}
	if len(others) > 0 {
		subgroups = append(subgroups, docSubgroup{Title: "Other", Items: others})
	}

	return subgroups
}

// groups は meta.groups の順に group を作る。複数の group に書かれた section は、先に書かれた側へ入れる。
func (b *navigationBuilder) groups() []docGroup {
	groups := []docGroup{}

	for _, config := range b.meta.groups {
		var sections []docSection
		for _, id := range config.ids {
			section := b.find(id)
			if section == nil {
				b.warn(`meta.groups: section id "` + id + `" は存在しないので無視します (group: ` + config.title + ")")

				continue
			}
			if b.placed[id] {
				b.warn(`meta.groups: section id "` + id + `" が複数グループに記載されています。"` + config.title + `" 側は無視します`)

				continue
			}
			b.placed[id] = true
			sections = append(sections, *section)
		}
		if len(sections) > 0 {
			groups = append(groups, docGroup{Title: config.title, Slug: slugify(config.title), Sections: sections})
		}
	}

	return groups
}

// unlistedGroup は、group にも参考資料にも置かれていない section を 1 つの group にまとめる。
// 該当が無いか、載せない設定なら空を返す。
func (b *navigationBuilder) unlistedGroup() []docGroup {
	var (
		ids      []string
		sections []docSection
	)
	for _, section := range b.sections {
		if b.placed[section.ID] || slices.Contains(b.meta.referenceLinks, section.ID) {
			continue
		}
		ids = append(ids, section.ID)
		sections = append(sections, *section)
	}
	if !b.meta.includeUnlisted || len(sections) == 0 {
		return nil
	}

	slices.SortStableFunc(sections, func(left, right docSection) int { return strings.Compare(left.Title, right.Title) })
	b.warn("meta.groups 未配置のセクション (" + strings.Join(ids, ", ") + `) を "Uncategorized" に集約しました`)

	return []docGroup{{Title: "Uncategorized", Slug: "uncategorized", Sections: sections}}
}

// referenceLinks は、meta.reference_links の section を代表の項目 1 つへのリンクにする。
// index.html があればそれを、無ければ先頭の項目を代表にする。
func (b *navigationBuilder) referenceLinks() []referenceLink {
	links := []referenceLink{}

	for _, id := range b.meta.referenceLinks {
		section := b.find(id)
		if section == nil {
			b.warn(`meta.reference_links: section id "` + id + `" は存在しないので無視します`)

			continue
		}
		if len(section.Items) == 0 {
			continue
		}

		primary := section.Items[0]
		if i := slices.IndexFunc(section.Items, func(item docItem) bool {
			return strings.HasSuffix(item.Path, "/"+indexFile)
		}); i >= 0 {
			primary = section.Items[i]
		}
		links = append(links, referenceLink{SectionID: id, Title: section.Title, Path: primary.Path, Source: primary.Source})
	}

	return links
}

func manifestSections(sections []manifestSection) []sectionSource {
	var sources []sectionSource

	for _, section := range sections {
		if !section.listed {
			continue
		}

		items := make([]docItem, 0, len(section.entries))
		for _, entry := range section.entries {
			items = append(items, docItem{
				Name:    autoTitle(path.Base(entry.dst)),
				Path:    replacePrefix(entry.dst, "docs/portal/", "./"),
				Lang:    languageOf(entry.dst), // doc-pair:line
				Source:  entry.src,
				GuideID: guideIDOf(entry.dst),
			})
		}
		sources = append(sources, sectionSource{id: section.name, fallbackTitle: autoTitle(section.name), items: items})
	}

	return sources
}

// directorySections は、index.html と、同じディレクトリに並ぶ Markdown を 1 つの section にする。
func directorySections(directories []discoveredDirectory, titles map[string]string) []sectionSource {
	var sources []sectionSource

	for _, directory := range directories {
		if !directory.hasIndexHTML && len(directory.files) == 0 {
			continue
		}

		var items []docItem
		if directory.hasIndexHTML {
			name, declared := titles[directory.name]
			if !declared {
				name = autoTitle(directory.name)
			}
			items = append(items, docItem{
				Name:    name,
				Path:    "../" + directory.name + "/" + indexFile,
				Lang:    languageAll, // doc-pair:line
				Source:  "docs/" + directory.name + "/" + indexFile,
				GuideID: directory.name,
			})
		}
		for _, file := range directory.files {
			items = append(items, markdownItem(directory.name, file))
		}
		sources = append(sources, sectionSource{id: directory.name, fallbackTitle: autoTitle(directory.name), items: items})
	}

	return sources
}

func rootSection(files []string) []sectionSource {
	if len(files) == 0 {
		return nil
	}

	items := make([]docItem, 0, len(files))
	for _, file := range files {
		items = append(items, markdownItem("", file))
	}

	return []sectionSource{{id: rootSectionID, fallbackTitle: "Architecture Docs", items: items}}
}

// markdownItem は、docs/ の下の directory で見つけた Markdown を項目にする。docs/ 直下なら directory は空。
func markdownItem(directory, file string) docItem {
	location := path.Join(directory, file)

	item := docItem{Name: autoTitle(file), Path: "../" + location, Source: "docs/" + location, GuideID: guideIDOf(file)}
	// doc-pair:begin
	switch {
	case strings.HasSuffix(file, japaneseSuffix):
		item.Lang = languageJapanese
		item.Path = "../ja/" + location
	case directory == specSection || strings.HasPrefix(directory, specSection+"/"):
		item.Lang = languageAll
	default:
		item.Lang = languageEnglish
	}
	// doc-pair:end

	return item
}

func compareItems(left, right docItem) int {
	// doc-pair:begin
	if left.Lang != right.Lang {
		return languageOrder(left.Lang) - languageOrder(right.Lang)
	}

	// doc-pair:end
	return strings.Compare(left.Name, right.Name)
}

// doc-pair:begin
func languageOf(name string) string {
	if strings.Contains(name, "/"+languageJapanese+"/") || strings.HasSuffix(name, japaneseSuffix) {
		return languageJapanese
	}

	return languageEnglish
}

func languageOrder(language string) int {
	return slices.Index([]string{languageEnglish, languageJapanese, languageAll}, language)
}

// doc-pair:end

// guideIDOf は、項目を小見出しへ割り当てるための識別子を返す。
//
// 拡張子は 1 つだけ落とす。続けて落とすと、foo.html.md と foo.html が同じ識別子になる。
func guideIDOf(name string) string {
	base := path.Base(name)

	for _, suffix := range []string{
		japaneseSuffix, // doc-pair:line
		markdownSuffix,
		htmlSuffix,
	} {
		if at := len(base) - len(suffix); at >= 0 && strings.EqualFold(base[at:], suffix) {
			return base[:at]
		}
	}

	return base
}

func itemsOf(items []docItem, guideID string) []docItem {
	var matched []docItem
	for _, item := range items {
		if guideID != "" && item.GuideID == guideID {
			matched = append(matched, item)
		}
	}

	return matched
}

func autoTitle(value string) string {
	title := strings.TrimSuffix(strings.TrimSuffix(value, markdownSuffix), "."+languageJapanese)
	title = strings.NewReplacer("-", " ", "_", " ").Replace(title)

	return wordStart.ReplaceAllStringFunc(title, strings.ToUpper)
}

func slugify(value string) string {
	return strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(value), "-"), "-")
}

func replacePrefix(value, prefix, replacement string) string {
	if rest, found := strings.CutPrefix(value, prefix); found {
		return replacement + rest
	}

	return value
}

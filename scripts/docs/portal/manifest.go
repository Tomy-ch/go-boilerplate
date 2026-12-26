package main

import (
	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

// metaKey は、目次の見出し構造を書く予約キー。これ以外のキーはすべて section になる。
const metaKey = "meta"

var errSectionNotListed = xerrors.New("section の配列である必要があります（meta 以外に map は置けません）")

// copyEntry は、正本の文書と、それを複製する先の対。
type copyEntry struct {
	section string
	src     string
	dst     string
}

// manifestSection は、manifest の section 1 つ。listed は、値がコピー対の配列だったかを表す。
type manifestSection struct {
	name    string
	entries []copyEntry
	listed  bool
}

// manifest は manifest.yaml の中身。meta は、マップであることだけを確かめて持つ。書かれていなければ nil になる。
type manifest struct {
	meta     *yaml.Node
	sections []manifestSection
}

type titledList struct {
	title string
	ids   []string
}

type sectionSubgroups struct {
	sectionID string
	subgroups []titledList
}

// portalMeta は meta の中身。目次の見出し構造を決める。
type portalMeta struct {
	language        string
	groups          []titledList
	includeUnlisted bool
	sectionTitles   map[string]string
	referenceLinks  []string
	subgroups       []sectionSubgroups
}

func parseManifest(body []byte) (manifest, error) {
	root, err := decodeDocument(body)
	if err != nil {
		return manifest{}, err
	}

	fields, err := mappingOf(root, "manifest")
	if err != nil {
		return manifest{}, err
	}

	var parsed manifest
	for _, f := range fields {
		if f.key == metaKey {
			if _, err := mappingOf(f.value, metaKey); err != nil {
				return manifest{}, err
			}
			parsed.meta = f.value

			continue
		}

		section, err := parseSection(f)
		if err != nil {
			return manifest{}, err
		}
		parsed.sections = append(parsed.sections, section)
	}

	return parsed, nil
}

func parseSection(f field) (manifestSection, error) {
	if resolved(f.value).Kind == yaml.MappingNode {
		return manifestSection{name: f.key}, nil
	}

	items, err := sequenceOf(f.value, f.key)
	if err != nil {
		return manifestSection{}, err
	}

	entries := make([]copyEntry, 0, len(items))
	for i, item := range items {
		entry, err := parseCopyEntry(item, f.key, indexed(f.key, i))
		if err != nil {
			return manifestSection{}, err
		}
		entries = append(entries, entry)
	}

	return manifestSection{name: f.key, entries: entries, listed: true}, nil
}

func parseCopyEntry(node *yaml.Node, section, at string) (copyEntry, error) {
	fields, err := mappingOf(node, at)
	if err != nil {
		return copyEntry{}, err
	}

	src, err := requiredString(node, fields, "src", at)
	if err != nil {
		return copyEntry{}, err
	}

	dst, err := requiredString(node, fields, "dst", at)
	if err != nil {
		return copyEntry{}, err
	}

	return copyEntry{section: section, src: src, dst: dst}, nil
}

// parseMeta は meta を読む。書かれていない項目は既定値になり、知らない項目は無視する。
func parseMeta(node *yaml.Node) (portalMeta, error) {
	meta := portalMeta{includeUnlisted: true}
	if node == nil {
		return meta, nil
	}

	fields, err := mappingOf(node, metaKey)
	if err != nil {
		return portalMeta{}, err
	}

	for _, f := range fields {
		if err := meta.set(f); err != nil {
			return portalMeta{}, err
		}
	}

	return meta, nil
}

func (m *portalMeta) set(f field) error {
	var err error

	at := metaKey + "." + f.key
	switch f.key {
	case "language":
		m.language, err = languageNameOf(f.value, at)
	case "groups":
		m.groups, err = titledListsOf(f.value, at, "sections")
	case "include_unlisted":
		m.includeUnlisted, err = boolOf(f.value, at)
	case "section_titles":
		m.sectionTitles, err = titlesOf(f.value, at)
	case "reference_links":
		m.referenceLinks, err = stringsOf(f.value, at)
	case "subgroups":
		m.subgroups, err = subgroupsOf(f.value, at)
	}

	return err
}

func languageNameOf(node *yaml.Node, at string) (string, error) {
	name, err := stringOf(node, at)
	if err != nil {
		return "", err
	}
	if name != languageEnglish && name != languageJapanese {
		return "", shapeError(node, at, "は en か ja である必要があります: "+name)
	}

	return name, nil
}

// titledListsOf は、title と、listKey に書かれた id の列を持つマップの配列を読む。
func titledListsOf(node *yaml.Node, at, listKey string) ([]titledList, error) {
	items, err := sequenceOf(node, at)
	if err != nil {
		return nil, err
	}

	lists := make([]titledList, 0, len(items))
	for i, item := range items {
		list, err := titledListOf(item, indexed(at, i), listKey)
		if err != nil {
			return nil, err
		}
		lists = append(lists, list)
	}

	return lists, nil
}

func titledListOf(node *yaml.Node, at, listKey string) (titledList, error) {
	fields, err := mappingOf(node, at)
	if err != nil {
		return titledList{}, err
	}

	title, err := requiredString(node, fields, "title", at)
	if err != nil {
		return titledList{}, err
	}

	value := find(fields, listKey)
	if value == nil {
		return titledList{title: title}, nil
	}

	ids, err := stringsOf(value, at+"."+listKey)
	if err != nil {
		return titledList{}, err
	}

	return titledList{title: title, ids: ids}, nil
}

func titlesOf(node *yaml.Node, at string) (map[string]string, error) {
	fields, err := mappingOf(node, at)
	if err != nil {
		return nil, err
	}

	titles := make(map[string]string, len(fields))
	for _, f := range fields {
		title, err := stringOf(f.value, at+"."+f.key)
		if err != nil {
			return nil, err
		}
		titles[f.key] = title
	}

	return titles, nil
}

func subgroupsOf(node *yaml.Node, at string) ([]sectionSubgroups, error) {
	fields, err := mappingOf(node, at)
	if err != nil {
		return nil, err
	}

	all := make([]sectionSubgroups, 0, len(fields))
	for _, f := range fields {
		lists, err := titledListsOf(f.value, at+"."+f.key, "items")
		if err != nil {
			return nil, err
		}
		all = append(all, sectionSubgroups{sectionID: f.key, subgroups: lists})
	}

	return all, nil
}

// copyEntries は、複製する対を書かれた順に返す。配列でない section があればエラーを返す。
func copyEntries(parsed manifest) ([]copyEntry, error) {
	var entries []copyEntry

	for _, section := range parsed.sections {
		if !section.listed {
			return nil, xerrors.Wrap(errSectionNotListed, section.name)
		}
		entries = append(entries, section.entries...)
	}

	return entries, nil
}

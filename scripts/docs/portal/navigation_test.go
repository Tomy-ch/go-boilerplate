package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// adrListed は、adr を group に載せる manifest の書き出し。
const adrListed = "meta: {groups: [{title: G, sections: [adr]}]}\n"

func build(t *testing.T, body string, docs discoveredDocs) (navigation, []string) {
	t.Helper()

	nav, warnings, err := buildNavigation(manifestOf(t, body), docs)
	require.NoError(t, err)

	return nav, warnings
}

func newBuilder(meta portalMeta, sections ...*docSection) *navigationBuilder {
	return &navigationBuilder{meta: meta, sections: sections, placed: map[string]bool{}}
}

func subgroupTitles(section docSection) []string {
	titles := make([]string, 0, len(section.Subgroups))
	for _, subgroup := range section.Subgroups {
		titles = append(titles, subgroup.Title)
	}

	return titles
}

func itemNames(items []docItem) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name)
	}

	return names
}

func Test_pageLanguage_UnmarshalJSON(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("en と ja を読む", func(t *testing.T) {
			t.Parallel()

			var english, japanese pageLanguage

			require.NoError(t, english.UnmarshalJSON([]byte(`"en"`)))
			require.NoError(t, japanese.UnmarshalJSON([]byte(`"ja"`)))
			assert.Equal(t, pageLanguage("en"), english)
			assert.Equal(t, pageLanguage("ja"), japanese)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空文字を、省略と見なさず拒む", func(t *testing.T) {
			t.Parallel()

			var language pageLanguage

			require.ErrorIs(t, language.UnmarshalJSON([]byte(`""`)), errInvalidLanguage)
			assert.Empty(t, language)
		})

		t.Run("文字列でない値を拒む", func(t *testing.T) {
			t.Parallel()

			var language pageLanguage

			require.ErrorIs(t, language.UnmarshalJSON([]byte("1")), errInvalidLanguage)
		})

		t.Run("2 回目の値を、上書きせずに拒む", func(t *testing.T) {
			t.Parallel()

			language := pageLanguage("en")

			require.ErrorIs(t, language.UnmarshalJSON([]byte(`"ja"`)), errInvalidLanguage)
			assert.Equal(t, pageLanguage("en"), language)
		})
	})
}

func Test_tool_generateNavigation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査の結果と manifest から docs.json を作る", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: adrListed, "docs/adr/a.md": ""}, nil)
			var stdout, stderr bytes.Buffer
			tl.stdout, tl.stderr = &stdout, &stderr

			require.NoError(t, tl.generateNavigation())

			var nav navigation
			require.NoError(t, json.Unmarshal([]byte(contentOf(t, tl, "docs/portal/docs.json")), &nav))
			require.Len(t, nav.Groups, 1)
			assert.Equal(t, "docs/adr/a.md", nav.Groups[0].Sections[0].Items[0].Source)
			assert.Equal(t, "✅ docs/portal/docs.json を生成しました（group 1 件）\n", stdout.String())
			assert.Empty(t, stderr.String())
		})

		t.Run("manifest が無ければ、見つけたものを未配置として載せて警告する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/adr/a.md": ""}, nil)
			makeDir(t, tl, "docs/portal")
			var stderr bytes.Buffer
			tl.stderr = &stderr

			require.NoError(t, tl.generateNavigation())
			assert.Contains(t, contentOf(t, tl, "docs/portal/docs.json"), "Uncategorized")
			assert.Contains(t, stderr.String(), "⚠ meta.groups 未配置のセクション (adr)")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("manifest を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, newTool(t, map[string]string{manifestFile: "[a]\n"}, nil).generateNavigation(), errManifestShape)
		})

		t.Run("docs を走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := newTool(t, nil, nil).generateNavigation()

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "read docs")
		})

		t.Run("meta を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: "meta: {language: fr}\n"}, nil)

			require.ErrorIs(t, tl.generateNavigation(), errManifestShape)
		})

		t.Run("警告を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: "{}\n", "docs/adr/a.md": ""}, nil)
			tl.stderr = &limitedWriter{}

			require.ErrorIs(t, tl.generateNavigation(), errWrite)
		})

		t.Run("載せる文書が 0 件なら、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: "{}\n"}, nil)

			require.ErrorIs(t, tl.generateNavigation(), errNoDocuments)
			assert.NoFileExists(t, tl.path("docs/portal/docs.json"))
		})

		t.Run("書く場所が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := newTool(t, map[string]string{"docs/adr/a.md": ""}, nil).generateNavigation()

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "write docs/portal/docs.json")
		})

		t.Run("生成を報告できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: adrListed, "docs/adr/a.md": ""}, nil)
			tl.stdout = &limitedWriter{}

			require.ErrorIs(t, tl.generateNavigation(), errWrite)
		})

		t.Run("group があっても中の文書が 0 件なら、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{manifestFile: adrListed + "adr: []\n"}, nil)

			require.ErrorIs(t, tl.generateNavigation(), errNoDocuments)
			assert.NoFileExists(t, tl.path("docs/portal/docs.json"))
		})
	})
}

func Test_tool_loadManifest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在れば読む", func(t *testing.T) {
			t.Parallel()

			parsed, err := newTool(t, map[string]string{"m.yaml": "adr: []\n"}, nil).loadManifest("m.yaml")

			require.NoError(t, err)
			assert.Equal(t, []manifestSection{{name: "adr", entries: []copyEntry{}, listed: true}}, parsed.sections)
		})

		t.Run("無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			parsed, err := newTool(t, nil, nil).loadManifest("m.yaml")

			require.NoError(t, err)
			assert.Equal(t, manifest{}, parsed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, nil).loadManifest(invalidName)

			require.ErrorIs(t, err, syscall.EINVAL)
		})

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, nil, nil)
			makeDir(t, tl, "m.yaml")

			_, err := tl.loadManifest("m.yaml")

			require.ErrorIs(t, err, syscall.EISDIR)
			require.ErrorContains(t, err, "read m.yaml")
		})
	})
}

func Test_encodeNavigation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 文字の字下げで、記号を変換せずに書く", func(t *testing.T) {
			t.Parallel()

			body, err := encodeNavigation(navigation{Title: "A & <B>", Groups: []docGroup{}, ReferenceLinks: []referenceLink{}})

			require.NoError(t, err)
			assert.Equal(t, []string{
				"{", `  "title": "A & <B>",`, `  "subtitle": "",`, `  "groups": [],`, `  "referenceLinks": []`, "}", "",
			}, strings.Split(string(body), "\n"))
		})
	})
}

func Test_buildNavigation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("manifest の section をカードに変換する", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {groups: [{title: Architecture, sections: [adr]}]}\n"+
				"adr: [{src: docs/adr/x.md, dst: docs/portal/guides/adr-x.md}]\n", discoveredDocs{})

			assert.Equal(t, []docGroup{{
				Title: "Architecture", Slug: "architecture",
				Sections: []docSection{{
					ID: "adr", Slug: "adr", Title: "Adr",
					Items: []docItem{{
						Name:    "Adr X",
						Path:    "./guides/adr-x.md",
						Lang:    "en", // doc-pair:line
						Source:  "docs/adr/x.md",
						GuideID: "adr-x",
					}},
				}},
			}}, nav.Groups)
		})

		t.Run("meta.section_titles で section 見出しを上書きする", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {section_titles: {adr: Decisions}, groups: [{title: G, sections: [adr]}]}\n"+
				"adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n", discoveredDocs{})

			assert.Equal(t, "Decisions", nav.Groups[0].Sections[0].Title)
		})

		// doc-pair:begin
		t.Run("対訳を日本語の項目として持ち、英語の後ろへ並べる", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, adrListed+"adr:\n  - {src: docs/adr/b.md, dst: docs/portal/guides/b.ja.md}\n"+
				"  - {src: docs/adr/a.md, dst: docs/portal/guides/a.md}\n", discoveredDocs{})

			items := nav.Groups[0].Sections[0].Items
			require.Len(t, items, 2)
			assert.Equal(t, []string{"en", "ja"}, []string{items[0].Lang, items[1].Lang})
		})
		// doc-pair:end

		t.Run("走査で見つけた docs/<dir> を section にする", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, adrListed, discoveredDocs{directories: []discoveredDirectory{{name: "adr", files: []string{"b.md", "a.md"}}}})

			assert.Equal(t, []string{"A", "B"}, itemNames(nav.Groups[0].Sections[0].Items))
		})

		t.Run("docs 直下の Markdown を architecture セクションへ集約する", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {groups: [{title: G, sections: [architecture]}]}\n", discoveredDocs{rootFiles: []string{"rules.md"}})

			section := nav.Groups[0].Sections[0]
			assert.Equal(t, "architecture", section.ID)
			assert.Equal(t, "Architecture Docs", section.Title)
		})

		t.Run("meta.subgroups で section 内を小見出しに割る", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta:\n  groups: [{title: G, sections: [controller]}]\n"+
				"  subgroups: {controller: [{title: Layer Top, items: [controller]}]}\n"+
				"controller:\n  - {src: a.md, dst: docs/portal/guides/controller.md}\n"+
				"  - {src: b.md, dst: docs/portal/guides/controller-server.md}\n", discoveredDocs{})

			assert.Equal(t, []string{"Layer Top", "Other"}, subgroupTitles(nav.Groups[0].Sections[0]))
		})

		t.Run("reference_links は groups から抜き、代表項目へのリンクにする", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {reference_links: [openapi]}\n"+
				"openapi: [{src: docs/openapi/index.html, dst: docs/portal/guides/openapi.md}]\n", discoveredDocs{})

			assert.Empty(t, nav.Groups)
			assert.Equal(t, []referenceLink{{
				SectionID: "openapi", Title: "Openapi", Path: "./guides/openapi.md", Source: "docs/openapi/index.html",
			}}, nav.ReferenceLinks)
		})

		t.Run("空の manifest でも見出しだけは組み立てる", func(t *testing.T) {
			t.Parallel()

			nav, warnings := build(t, "{}\n", discoveredDocs{})

			assert.Equal(t, navigation{
				Title: portalTitle, Subtitle: portalSubtitle, Groups: []docGroup{}, ReferenceLinks: []referenceLink{},
			}, nav)
			assert.Empty(t, warnings)
		})

		t.Run("meta.language の日本語指定を目次データへ引き継ぐ", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {language: ja}\n", discoveredDocs{})

			assert.Equal(t, pageLanguage("ja"), nav.Language)
		})

		t.Run("公開対象を絞ると未配置の ADR と設計文書を表示しない", func(t *testing.T) {
			t.Parallel()

			nav, warnings := build(t, "meta: {groups: [{title: Specs, sections: [spec/domain]}], include_unlisted: false}\n"+
				"spec/domain: [{src: docs/spec/domain/purchase.md, dst: docs/portal/guides/purchase.md}]\n"+
				"adr: [{src: docs/adr/x.md, dst: docs/portal/guides/adr-x.md}]\n"+
				"design: [{src: docs/design/rest.md, dst: docs/portal/guides/rest.md}]\n", discoveredDocs{})

			require.Len(t, nav.Groups, 1)
			assert.Equal(t, "Specs", nav.Groups[0].Title)
			assert.Empty(t, warnings)
		})

		t.Run("未配置の section を Uncategorized へ集約して警告する", func(t *testing.T) {
			t.Parallel()

			nav, warnings := build(t, "adr: [{src: a.md, dst: docs/portal/guides/a.md}]\n", discoveredDocs{})

			require.Len(t, nav.Groups, 1)
			assert.Equal(t, "Uncategorized", nav.Groups[0].Title)
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], "Uncategorized")
		})

		t.Run("中身の無い docs/<dir> を section にしない", func(t *testing.T) {
			t.Parallel()

			nav, warnings := build(t, "{}\n", discoveredDocs{directories: []discoveredDirectory{{name: "empty"}}})

			assert.Empty(t, nav.Groups)
			assert.Empty(t, warnings)
		})

		t.Run("meta 以外に map を置いた section をカードにしない", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "adr: {src: a.md}\n", discoveredDocs{})

			assert.Empty(t, nav.Groups)
		})

		t.Run("guide id を導けない項目を空の guide id で小見出しへ束ねない", func(t *testing.T) {
			t.Parallel()

			nav, warnings := build(t, "meta: {groups: [{title: G, sections: [adr]}], subgroups: {adr: [{title: T, items: ['']}]}}\n"+
				"adr: [{src: docs/adr/.md, dst: docs/portal/guides/.md}]\n", discoveredDocs{})

			assert.Equal(t, []string{"Other"}, subgroupTitles(nav.Groups[0].Sections[0]))
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], `guide id "" は存在しない`)
		})

		// doc-pair:begin
		t.Run("index.html のカードを英語と日本語の後ろへ置く", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {groups: [{title: G, sections: [godoc]}]}\n", discoveredDocs{
				directories: []discoveredDirectory{{name: "godoc", hasIndexHTML: true, files: []string{"b.ja.md", "a.md"}}},
			})

			assert.Equal(t, []string{"A", "B", "Godoc"}, itemNames(nav.Groups[0].Sections[0].Items))
		})
		// doc-pair:end

		// doc-pair:begin
		t.Run("docs 直下に対訳しか無くても architecture セクションへ集約する", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {groups: [{title: G, sections: [architecture]}]}\n", discoveredDocs{rootFiles: []string{"rules.ja.md"}})

			assert.Equal(t, []docItem{{
				Name: "Rules", Path: "../ja/rules.ja.md", Lang: "ja", Source: "docs/rules.ja.md", GuideID: "rules",
			}}, nav.Groups[0].Sections[0].Items)
		})
		// doc-pair:end

		t.Run("小見出しが 1 つも成立しない section には、subgroups を書かない", func(t *testing.T) {
			t.Parallel()

			nav, _ := build(t, "meta: {groups: [{title: G, sections: [adr]}], subgroups: {adr: [{title: T}]}}\nadr: []\n", discoveredDocs{})

			require.Len(t, nav.Groups, 1)
			body, err := encodeNavigation(nav)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "subgroups")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("meta を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, _, err := buildNavigation(manifestOf(t, "meta: {language: fr}\n"), discoveredDocs{})

			require.ErrorIs(t, err, errManifestShape)
		})
	})
}

func Test_navigationBuilder_warn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれた順に残す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{})
			b.warn("1")
			b.warn("2")

			assert.Equal(t, []string{"1", "2"}, b.warnings)
		})
	})
}

func Test_navigationBuilder_find(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("id の section を返す", func(t *testing.T) {
			t.Parallel()

			section := &docSection{ID: "adr"}

			assert.Same(t, section, newBuilder(portalMeta{}, &docSection{ID: "design"}, section).find("adr"))
		})

		t.Run("無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, newBuilder(portalMeta{}).find("adr"))
		})
	})
}

func Test_navigationBuilder_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ id の項目を 1 つの section へまとめ、見出しは先に来た側を使う", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{})
			b.add(sectionSource{id: "Get Started", fallbackTitle: "First", items: []docItem{{Path: "a"}}})
			b.add(sectionSource{id: "Get Started", fallbackTitle: "Second", items: []docItem{{Path: "b"}}})

			require.Len(t, b.sections, 1)
			assert.Equal(t, docSection{
				ID: "Get Started", Slug: "get-started", Title: "First", Items: []docItem{{Path: "a"}, {Path: "b"}},
			}, *b.sections[0])
		})

		t.Run("meta に見出しがあれば、それを使う", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{sectionTitles: map[string]string{"adr": "Decisions"}})
			b.add(sectionSource{id: "adr", fallbackTitle: "Adr"})

			assert.Equal(t, "Decisions", b.sections[0].Title)
		})

		t.Run("同じ path のカードを 2 枚出さずに警告する", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{})
			b.add(sectionSource{id: "adr", items: []docItem{{Path: "a.md", Name: "1"}, {Path: "a.md", Name: "2"}}})

			assert.Equal(t, []string{"1"}, itemNames(b.sections[0].Items))
			assert.Equal(t, []string{`重複 item をスキップ: section="adr" path="a.md"`}, b.warnings)
		})
	})
}

func Test_navigationBuilder_applySubgroups(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定された section にだけ小見出しを付ける", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(
				portalMeta{subgroups: []sectionSubgroups{{sectionID: "adr", subgroups: []titledList{{title: "T", ids: []string{"a"}}}}}},
				&docSection{ID: "adr", Items: []docItem{{GuideID: "a"}}}, &docSection{ID: "design", Items: []docItem{{GuideID: "a"}}},
			)
			b.applySubgroups()

			assert.Equal(t, []string{"T"}, subgroupTitles(*b.sections[0]))
			assert.Empty(t, b.sections[1].Subgroups)
		})

		t.Run("存在しない subgroups の section id を無視して警告する", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{subgroups: []sectionSubgroups{{sectionID: "ghost"}}})
			b.applySubgroups()

			assert.Equal(t, []string{`meta.subgroups: section id "ghost" は存在しないので無視します`}, b.warnings)
		})
	})
}

func Test_navigationBuilder_resolveSubgroups(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれた順に割り当て、残りを末尾の Other へ寄せる", func(t *testing.T) {
			t.Parallel()

			section := &docSection{ID: "adr", Items: []docItem{{Name: "A", GuideID: "a"}, {Name: "B", GuideID: "b"}, {Name: "C", GuideID: "c"}}}

			subgroups := newBuilder(portalMeta{}).resolveSubgroups(section, []titledList{{title: "T", ids: []string{"c", "a"}}})

			assert.Equal(t, []docSubgroup{
				{Title: "T", Items: []docItem{{Name: "C", GuideID: "c"}, {Name: "A", GuideID: "a"}}},
				{Title: "Other", Items: []docItem{{Name: "B", GuideID: "b"}}},
			}, subgroups)
		})

		t.Run("全ての項目が小見出しへ収まれば Other を作らない", func(t *testing.T) {
			t.Parallel()

			section := &docSection{ID: "adr", Items: []docItem{{GuideID: "a"}}}

			subgroups := newBuilder(portalMeta{}).resolveSubgroups(section, []titledList{{title: "T", ids: []string{"a"}}})

			require.Len(t, subgroups, 1)
			assert.Equal(t, "T", subgroups[0].Title)
		})

		t.Run("存在しない guide id を小見出しから外して警告する", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{})
			section := &docSection{ID: "adr", Items: []docItem{{GuideID: "a"}}}

			subgroups := b.resolveSubgroups(section, []titledList{{title: "T", ids: []string{"ghost"}}})

			require.Len(t, subgroups, 1)
			assert.Equal(t, "Other", subgroups[0].Title)
			assert.Equal(t, []string{`meta.subgroups[adr][T]: guide id "ghost" は存在しないので無視します`}, b.warnings)
		})

		t.Run("小見出しが 1 つも成立しなければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, newBuilder(portalMeta{}).resolveSubgroups(&docSection{ID: "adr"}, []titledList{{title: "T"}}))
		})
	})
}

func Test_navigationBuilder_groups(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("meta.groups の順に group を作り、置いた section を控える", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(
				portalMeta{groups: []titledList{{title: "Second One", ids: []string{"b"}}, {title: "First", ids: []string{"a"}}}},
				&docSection{ID: "a"}, &docSection{ID: "b"},
			)

			assert.Equal(t, []docGroup{
				{Title: "Second One", Slug: "second-one", Sections: []docSection{{ID: "b"}}},
				{Title: "First", Slug: "first", Sections: []docSection{{ID: "a"}}},
			}, b.groups())
			assert.Equal(t, map[string]bool{"a": true, "b": true}, b.placed)
		})

		t.Run("存在しない section id を無視して警告し、空の group は作らない", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{groups: []titledList{{title: "G", ids: []string{"ghost"}}}})

			assert.Empty(t, b.groups())
			assert.Equal(t, []string{`meta.groups: section id "ghost" は存在しないので無視します (group: G)`}, b.warnings)
		})

		t.Run("複数グループへ書かれた section id は先勝ちにして警告する", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(
				portalMeta{groups: []titledList{{title: "First", ids: []string{"adr"}}, {title: "Second", ids: []string{"adr"}}}},
				&docSection{ID: "adr"},
			)

			groups := b.groups()

			require.Len(t, groups, 1)
			assert.Equal(t, "First", groups[0].Title)
			assert.Equal(t, []string{`meta.groups: section id "adr" が複数グループに記載されています。"Second" 側は無視します`}, b.warnings)
		})
	})
}

func Test_navigationBuilder_unlistedGroup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未配置の section を見出し順に 1 つの group へまとめて警告する", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{includeUnlisted: true}, &docSection{ID: "zeta", Title: "Zeta"}, &docSection{ID: "alpha", Title: "Alpha"})

			assert.Equal(t, []docGroup{{
				Title: "Uncategorized", Slug: "uncategorized",
				Sections: []docSection{{ID: "alpha", Title: "Alpha"}, {ID: "zeta", Title: "Zeta"}},
			}}, b.unlistedGroup())
			assert.Equal(t, []string{`meta.groups 未配置のセクション (zeta, alpha) を "Uncategorized" に集約しました`}, b.warnings)
		})

		t.Run("すべて配置済みか参考資料なら空を返す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{includeUnlisted: true, referenceLinks: []string{"godoc"}}, &docSection{ID: "adr"}, &docSection{ID: "godoc"})
			b.placed["adr"] = true

			assert.Empty(t, b.unlistedGroup())
			assert.Empty(t, b.warnings)
		})

		t.Run("載せない設定なら、警告もせず空を返す", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{}, &docSection{ID: "adr"})

			assert.Empty(t, b.unlistedGroup())
			assert.Empty(t, b.warnings)
		})
	})
}

func Test_navigationBuilder_referenceLinks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Markdown が同居しても HTML リファレンスを代表に選ぶ", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{referenceLinks: []string{"godoc"}}, &docSection{ID: "godoc", Title: "Godoc", Items: []docItem{
				{Path: "../godoc/README.md", Source: "docs/godoc/README.md"}, {Path: "../godoc/index.html", Source: "docs/godoc/index.html"},
			}})

			assert.Equal(t, []referenceLink{{
				SectionID: "godoc", Title: "Godoc", Path: "../godoc/index.html", Source: "docs/godoc/index.html",
			}}, b.referenceLinks())
		})

		t.Run("index.html が無ければ先頭の項目を代表にする", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{referenceLinks: []string{"adr"}}, &docSection{ID: "adr", Items: []docItem{{Path: "a.md"}, {Path: "b.md"}}})

			links := b.referenceLinks()

			require.Len(t, links, 1)
			assert.Equal(t, "a.md", links[0].Path)
		})

		t.Run("存在しない reference_links の section id を無視して警告する", func(t *testing.T) {
			t.Parallel()

			b := newBuilder(portalMeta{referenceLinks: []string{"ghost"}})

			assert.Empty(t, b.referenceLinks())
			assert.Equal(t, []string{`meta.reference_links: section id "ghost" は存在しないので無視します`}, b.warnings)
		})

		t.Run("項目を持たない section は reference link にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, newBuilder(portalMeta{referenceLinks: []string{"adr"}}, &docSection{ID: "adr"}).referenceLinks())
		})
	})
}

func Test_manifestSections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コピー対を項目に変換する", func(t *testing.T) {
			t.Parallel()

			sources := manifestSections([]manifestSection{{
				name: "get-started", listed: true, entries: []copyEntry{{src: "README.md", dst: "docs/portal/guides/read_me.md"}},
			}})

			require.Len(t, sources, 1)
			assert.Equal(t, "get-started", sources[0].id)
			assert.Equal(t, "Get Started", sources[0].fallbackTitle)
			require.Len(t, sources[0].items, 1)
			item := sources[0].items[0]
			assert.Equal(
				t,
				[]string{"Read Me", "./guides/read_me.md", "README.md", "read_me"},
				[]string{item.Name, item.Path, item.Source, item.GuideID},
			)
		})

		t.Run("配列でない section は飛ばす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, manifestSections([]manifestSection{{name: "adr"}}))
		})
	})
}

func Test_directorySections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("index.html を持つ section は言語を問わない 1 枚のカードにする", func(t *testing.T) {
			t.Parallel()

			sources := directorySections([]discoveredDirectory{{name: "godoc", hasIndexHTML: true}}, nil)

			assert.Equal(t, []sectionSource{{id: "godoc", fallbackTitle: "Godoc", items: []docItem{{
				Name:    "Godoc",
				Path:    "../godoc/index.html",
				Lang:    "all", // doc-pair:line
				Source:  "docs/godoc/index.html",
				GuideID: "godoc",
			}}}}, sources)
		})

		t.Run("index.html のカードの名前は、meta の見出しを優先する", func(t *testing.T) {
			t.Parallel()

			sources := directorySections([]discoveredDirectory{{name: "godoc", hasIndexHTML: true}}, map[string]string{"godoc": "Go API"})

			require.Len(t, sources, 1)
			assert.Equal(t, []string{"Go API"}, itemNames(sources[0].items))
		})

		t.Run("index.html と Markdown を同じ section に並べる", func(t *testing.T) {
			t.Parallel()

			sources := directorySections([]discoveredDirectory{{name: "godoc", hasIndexHTML: true, files: []string{"a.md"}}}, nil)

			require.Len(t, sources, 1)
			assert.Equal(t, []string{"Godoc", "A"}, itemNames(sources[0].items))
		})

		t.Run("中身の無いディレクトリは飛ばす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, directorySections([]discoveredDirectory{{name: "empty"}}, nil))
		})
	})
}

func Test_rootSection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("docs 直下の Markdown を 1 つの section にする", func(t *testing.T) {
			t.Parallel()

			sources := rootSection([]string{"rules.md"})

			require.Len(t, sources, 1)
			assert.Equal(t, "architecture", sources[0].id)
			require.Len(t, sources[0].items, 1)
			assert.Equal(t, "docs/rules.md", sources[0].items[0].Source)
		})

		t.Run("Markdown が無ければ section を作らない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, rootSection(nil))
		})
	})
}

func Test_markdownItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// doc-pair:begin
		t.Run("対訳は日本語の項目にし、docs/ja を指す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, docItem{
				Name: "Rules", Path: "../ja/rules.ja.md", Lang: "ja", Source: "docs/rules.ja.md", GuideID: "rules",
			}, markdownItem("", "rules.ja.md"))
		})
		// doc-pair:end

		// doc-pair:begin
		t.Run("対訳のない Spec は両言語の目次に置く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "all", markdownItem("spec", "README.md").Lang)
			assert.Equal(t, "all", markdownItem("spec/domain", "product/category.md").Lang)
			assert.Equal(t, "en", markdownItem("specs", "a.md").Lang)
		})
		// doc-pair:end

		t.Run("ディレクトリの中の Markdown を項目にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, docItem{
				Name:    "A B",
				Path:    "../adr/a-b.md",
				Lang:    "en", // doc-pair:line
				Source:  "docs/adr/a-b.md",
				GuideID: "a-b",
			}, markdownItem("adr", "a-b.md"))
		})

		t.Run("docs 直下の Markdown を項目にする", func(t *testing.T) {
			t.Parallel()

			item := markdownItem("", "rules.md")

			assert.Equal(t, "../rules.md", item.Path)
			assert.Equal(t, "docs/rules.md", item.Source)
		})
	})
}

func Test_compareItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// doc-pair:begin
		t.Run("言語が違えば、名前より先に英語、日本語、共通の順で並べる", func(t *testing.T) {
			t.Parallel()

			assert.Negative(t, compareItems(docItem{Name: "B", Lang: "en"}, docItem{Name: "A", Lang: "ja"}))
			assert.Negative(t, compareItems(docItem{Name: "B", Lang: "ja"}, docItem{Name: "A", Lang: "all"}))
		})
		// doc-pair:end

		t.Run("名前の順に並べる", func(t *testing.T) {
			t.Parallel()

			assert.Negative(t, compareItems(docItem{Name: "A"}, docItem{Name: "B"}))
			assert.Positive(t, compareItems(docItem{Name: "B"}, docItem{Name: "A"}))
			assert.Zero(t, compareItems(docItem{Name: "A"}, docItem{Name: "A"}))
		})
	})
}

// doc-pair:begin
func Test_languageOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対訳の拡張子か、ja の下にあれば日本語にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "ja", languageOf("docs/portal/guides/a.ja.md"))
			assert.Equal(t, "ja", languageOf("docs/portal/guides/ja/a.md"))
		})

		t.Run("それ以外は英語にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "en", languageOf("docs/portal/guides/ninja/a.md"))
		})
	})
}

func Test_languageOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英語、日本語、共通の順に並べる", func(t *testing.T) {
			t.Parallel()

			assert.Less(t, languageOrder("en"), languageOrder("ja"))
			assert.Less(t, languageOrder("ja"), languageOrder("all"))
		})
	})
}

// doc-pair:end

func Test_guideIDOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拡張子を落として識別子にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "rules", guideIDOf("docs/portal/guides/rules.md"))
			assert.Equal(t, "rules", guideIDOf("rules.MD"))
		})

		// doc-pair:begin
		t.Run("英語と日本語の対を同じ識別子へ寄せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "rules", guideIDOf("docs/portal/guides/rules.ja.md"))
		})
		// doc-pair:end

		t.Run("html の 1 段だけを落とす（foo.html.md と foo.html を混ぜない）", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "foo.html", guideIDOf("foo.html.md"))
			assert.Equal(t, "foo", guideIDOf("foo.html"))
		})

		t.Run("拡張子を持たない名前はそのまま使う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "coverage", guideIDOf("docs/coverage"))
		})
	})
}

func Test_itemsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("識別子の合う項目をすべて返す", func(t *testing.T) {
			t.Parallel()

			items := []docItem{{Name: "1", GuideID: "a"}, {Name: "2", GuideID: "b"}, {Name: "3", GuideID: "a"}}

			assert.Equal(t, []string{"1", "3"}, itemNames(itemsOf(items, "a")))
		})

		t.Run("空の識別子には何も合わせない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, itemsOf([]docItem{{Name: "1"}}, ""))
		})
	})
}

func Test_autoTitle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拡張子を落として語頭を大文字にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "Rest Design", autoTitle("rest-design.md"))
		})

		// doc-pair:begin
		t.Run("対訳の拡張子も落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "Rest Design", autoTitle("rest-design.ja.md"))
		})
		// doc-pair:end

		t.Run("アンダースコアも語の区切りにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "Make Commands", autoTitle("make_commands"))
		})
	})
}

func Test_slugify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英数字以外を繋ぎに畳む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "get-started", slugify("Get Started"))
		})

		t.Run("前後の繋ぎを落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "api-contracts", slugify("  API Contracts  "))
		})
	})
}

func Test_replacePrefix(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭が合えば置き換える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "./guides/a.md", replacePrefix("docs/portal/guides/a.md", "docs/portal/", "./"))
		})

		t.Run("先頭が合わなければ、そのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "x/docs/portal/a.md", replacePrefix("x/docs/portal/a.md", "docs/portal/", "./"))
		})
	})
}

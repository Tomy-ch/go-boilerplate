package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func manifestOf(t *testing.T, body string) manifest {
	t.Helper()

	parsed, err := parseManifest([]byte(body))
	require.NoError(t, err)

	return parsed
}

func sectionNames(entries []copyEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.section)
	}

	return names
}

func Test_parseManifest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("meta と section を分け、section は書かれた順に持つ", func(t *testing.T) {
			t.Parallel()

			parsed, err := parseManifest([]byte("b: []\nmeta: {}\na: []\n"))

			require.NoError(t, err)
			assert.NotNil(t, parsed.meta)
			require.Len(t, parsed.sections, 2)
			assert.Equal(t, []string{"b", "a"}, []string{parsed.sections[0].name, parsed.sections[1].name})
		})

		t.Run("meta が無ければ nil にする", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, manifestOf(t, "adr: []\n").meta)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("YAML として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseManifest([]byte("a: [\n"))

			require.ErrorContains(t, err, "parse manifest")
		})

		t.Run("根がマップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseManifest([]byte("[a]\n"))

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "manifest（1 行目）はマップ")
		})

		t.Run("section を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseManifest([]byte("adr: 1\n"))

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "adr（1 行目）は配列")
		})

		t.Run("meta がマップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseManifest([]byte("meta: true\nadr: []\n"))

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "meta（1 行目）はマップ")
		})
	})
}

func Test_parseSection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コピー対の配列を読む", func(t *testing.T) {
			t.Parallel()

			section, err := parseSection(field{key: "adr", value: nodeOf(t, "[{src: a.md, dst: b.md}]\n")})

			require.NoError(t, err)
			assert.Equal(t, manifestSection{
				name: "adr", entries: []copyEntry{{section: "adr", src: "a.md", dst: "b.md"}}, listed: true,
			}, section)
		})

		t.Run("マップなら、配列でない印を付けて返す", func(t *testing.T) {
			t.Parallel()

			section, err := parseSection(field{key: "adr", value: nodeOf(t, "{src: a.md}\n")})

			require.NoError(t, err)
			assert.Equal(t, manifestSection{name: "adr"}, section)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配列でもマップでもなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseSection(field{key: "adr", value: nodeOf(t, "a\n")})

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "adr（1 行目）は配列")
		})

		t.Run("コピー対を読めなければ、何番目かを添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseSection(field{key: "adr", value: nodeOf(t, "[{src: a, dst: b}, {src: a}]\n")})

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "adr[1]")
		})
	})
}

func Test_parseCopyEntry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない項目を無視して読む", func(t *testing.T) {
			t.Parallel()

			entry, err := parseCopyEntry(nodeOf(t, "{src: a.md, dst: b.md, note: x}\n"), "adr", "adr[0]")

			require.NoError(t, err)
			assert.Equal(t, copyEntry{section: "adr", src: "a.md", dst: "b.md"}, entry)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseCopyEntry(nodeOf(t, "a\n"), "adr", "adr[0]")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "はマップ")
		})

		t.Run("dst を欠いたコピー対を、欠けた項目が分かる形で拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseCopyEntry(nodeOf(t, "{src: a.md}\n"), "adr", "adr[0]")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "に dst がありません")
		})

		t.Run("src を欠いたコピー対を、欠けた項目が分かる形で拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseCopyEntry(nodeOf(t, "{dst: a.md}\n"), "adr", "adr[0]")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "に src がありません")
		})
	})
}

func Test_parseMeta(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれていなければ既定値にする", func(t *testing.T) {
			t.Parallel()

			meta, err := parseMeta(nil)

			require.NoError(t, err)
			assert.Equal(t, portalMeta{includeUnlisted: true}, meta)
		})

		t.Run("書かれた項目を読む", func(t *testing.T) {
			t.Parallel()

			meta, err := parseMeta(nodeOf(t, "language: ja\nreference_links: [godoc]\n"))

			require.NoError(t, err)
			assert.Equal(t, portalMeta{language: "ja", includeUnlisted: true, referenceLinks: []string{"godoc"}}, meta)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseMeta(nodeOf(t, "[a]\n"))

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "meta（1 行目）はマップ")
		})

		t.Run("項目を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseMeta(nodeOf(t, "language: 1\n"))

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "meta.language")
		})
	})
}

func Test_portalMeta_set(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("項目ごとに値を入れる", func(t *testing.T) {
			t.Parallel()

			var meta portalMeta
			require.NoError(t, meta.set(field{key: "language", value: nodeOf(t, "en\n")}))
			require.NoError(t, meta.set(field{key: "groups", value: nodeOf(t, "[{title: G, sections: [adr]}]\n")}))
			require.NoError(t, meta.set(field{key: "include_unlisted", value: nodeOf(t, "true\n")}))
			require.NoError(t, meta.set(field{key: "section_titles", value: nodeOf(t, "{adr: Decisions}\n")}))
			require.NoError(t, meta.set(field{key: "reference_links", value: nodeOf(t, "[godoc]\n")}))
			require.NoError(t, meta.set(field{key: "subgroups", value: nodeOf(t, "{adr: [{title: T, items: [a]}]}\n")}))

			assert.Equal(t, portalMeta{
				language:        "en",
				groups:          []titledList{{title: "G", ids: []string{"adr"}}},
				includeUnlisted: true,
				sectionTitles:   map[string]string{"adr": "Decisions"},
				referenceLinks:  []string{"godoc"},
				subgroups:       []sectionSubgroups{{sectionID: "adr", subgroups: []titledList{{title: "T", ids: []string{"a"}}}}},
			}, meta)
		})

		t.Run("知らない項目は無視する", func(t *testing.T) {
			t.Parallel()

			var meta portalMeta

			require.NoError(t, meta.set(field{key: "note", value: nodeOf(t, "1\n")}))
			assert.Equal(t, portalMeta{}, meta)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の形が違えば、項目の名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			err := new(portalMeta).set(field{key: "include_unlisted", value: nodeOf(t, "1\n")})

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "meta.include_unlisted")
		})
	})
}

func Test_languageNameOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("en と ja を受け付ける", func(t *testing.T) {
			t.Parallel()

			english, err := languageNameOf(nodeOf(t, "en\n"), "meta.language")
			require.NoError(t, err)
			japanese, err := languageNameOf(nodeOf(t, "ja\n"), "meta.language")
			require.NoError(t, err)

			assert.Equal(t, "en", english)
			assert.Equal(t, "ja", japanese)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの言語なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := languageNameOf(nodeOf(t, "fr\n"), "meta.language")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "en か ja である必要があります: fr")
		})

		t.Run("文字列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := languageNameOf(nodeOf(t, "1\n"), "meta.language")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "は文字列")
		})
	})
}

func Test_titledListsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			lists, err := titledListsOf(nodeOf(t, "[{title: B}, {title: A, items: [x]}]\n"), "at", "items")

			require.NoError(t, err)
			assert.Equal(t, []titledList{{title: "B"}, {title: "A", ids: []string{"x"}}}, lists)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titledListsOf(nodeOf(t, "a\n"), "at", "items")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "は配列")
		})

		t.Run("要素を読めなければ、何番目かを添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titledListsOf(nodeOf(t, "[{title: A}, {}]\n"), "at", "items")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "at[1]")
		})
	})
}

func Test_titledListOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しと id の列を読む", func(t *testing.T) {
			t.Parallel()

			list, err := titledListOf(nodeOf(t, "{title: G, sections: [b, a]}\n"), "at", "sections")

			require.NoError(t, err)
			assert.Equal(t, titledList{title: "G", ids: []string{"b", "a"}}, list)
		})

		t.Run("id の列が無ければ、見出しだけを返す", func(t *testing.T) {
			t.Parallel()

			list, err := titledListOf(nodeOf(t, "{title: G, items: [a]}\n"), "at", "sections")

			require.NoError(t, err)
			assert.Equal(t, titledList{title: "G"}, list)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titledListOf(nodeOf(t, "a\n"), "at", "items")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "はマップ")
		})

		t.Run("見出しが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titledListOf(nodeOf(t, "{items: [a]}\n"), "at", "items")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "に title がありません")
		})

		t.Run("id の列を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titledListOf(nodeOf(t, "{title: G, items: [1]}\n"), "at", "items")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "at.items[0]")
		})
	})
}

func Test_titlesOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("section と見出しの対応を返す", func(t *testing.T) {
			t.Parallel()

			titles, err := titlesOf(nodeOf(t, "{adr: Decisions}\n"), "meta.section_titles")

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"adr": "Decisions"}, titles)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titlesOf(nodeOf(t, "a\n"), "at")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "はマップ")
		})

		t.Run("見出しが文字列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := titlesOf(nodeOf(t, "{adr: 1}\n"), "at")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "at.adr")
		})
	})
}

func Test_subgroupsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("section ごとの小見出しを、書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			all, err := subgroupsOf(nodeOf(t, "{b: [{title: T, items: [x]}], a: []}\n"), "at")

			require.NoError(t, err)
			assert.Equal(t, []sectionSubgroups{
				{sectionID: "b", subgroups: []titledList{{title: "T", ids: []string{"x"}}}},
				{sectionID: "a", subgroups: []titledList{}},
			}, all)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := subgroupsOf(nodeOf(t, "a\n"), "at")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "はマップ")
		})

		t.Run("小見出しを読めなければ、section の名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := subgroupsOf(nodeOf(t, "{adr: 1}\n"), "at")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "at.adr")
		})
	})
}

func Test_copyEntries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("section ごとのコピー対を section 名を添えて取り出す", func(t *testing.T) {
			t.Parallel()

			entries, err := copyEntries(manifestOf(t, "adr:\n  - {src: docs/adr/0001.md, dst: docs/portal/guides/0001.md}\n"))

			require.NoError(t, err)
			assert.Equal(t, []copyEntry{{section: "adr", src: "docs/adr/0001.md", dst: "docs/portal/guides/0001.md"}}, entries)
		})

		t.Run("meta を複製対象から外す", func(t *testing.T) {
			t.Parallel()

			entries, err := copyEntries(manifestOf(t, "meta: {groups: [{title: A, sections: [adr]}]}\nadr: [{src: a.md, dst: b.md}]\n"))

			require.NoError(t, err)
			assert.Equal(t, []string{"adr"}, sectionNames(entries))
		})

		t.Run("複数の section を順に並べる", func(t *testing.T) {
			t.Parallel()

			entries, err := copyEntries(manifestOf(t, "plan: [{src: b.md, dst: b.md}]\nadr: [{src: a.md, dst: a.md}]\n"))

			require.NoError(t, err)
			assert.Equal(t, []string{"plan", "adr"}, sectionNames(entries))
		})

		t.Run("空の manifest を空の結果にする", func(t *testing.T) {
			t.Parallel()

			entries, err := copyEntries(manifestOf(t, "{}\n"))

			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("meta 以外に map を置いた manifest を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := copyEntries(manifestOf(t, "adr: {src: a.md}\n"))

			require.ErrorIs(t, err, errSectionNotListed)
			require.ErrorContains(t, err, "adr")
		})
	})
}

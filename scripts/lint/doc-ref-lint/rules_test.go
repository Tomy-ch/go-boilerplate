package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	knownNumber = "0006"
	knownSlug   = "structural-safety-via-tooling"
	knownADR    = "ADR-" + knownNumber
	unknownADR  = "ADR-" + "9999"
	adrDir      = "adr/"
)

func knownADRs() adrIndex { return adrIndex{knownNumber: knownSlug} }

func structuredEntry(id, slug string) string {
	return "    interpreted_by:\n      - kind: adr\n        id: \"" + id + "\"\n        slug: " + slug + "\n"
}

func Test_finding_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルと内容をつなぐ", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a.md: 壊れている", finding{"a.md", "壊れている"}.String())
		})
	})
}

func Test_newADRIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号と題の綴りを索引にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, knownADRs(), newADRIndex([]string{"docs/adr/" + knownNumber + "-" + knownSlug + ".md"}))
		})

		// doc-pair:begin
		t.Run("訳があっても正本の綴りを使う", func(t *testing.T) {
			t.Parallel()

			name := "docs/adr/" + knownNumber + "-" + knownSlug
			assert.Equal(t, knownADRs(), newADRIndex([]string{name + ".ja.md", name + ".md"}))
		})
		// doc-pair:end
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ADR の形でないパスを無視する", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, newADRIndex([]string{"docs/rules.md", "docs/adr/README.md"}))
		})
	})
}

func Test_adrIndex_numberOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("綴りから番号を返す", func(t *testing.T) {
			t.Parallel()

			number, ok := knownADRs().numberOf(knownSlug)
			assert.True(t, ok)
			assert.Equal(t, knownNumber, number)
		})

		t.Run("同じ綴りが 2 つあれば大きい番号を返す", func(t *testing.T) {
			t.Parallel()

			number, ok := adrIndex{"0001": "same", "0002": "same"}.numberOf("same")
			assert.True(t, ok)
			assert.Equal(t, "0002", number)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い綴りは見つからないと返す", func(t *testing.T) {
			t.Parallel()

			_, ok := knownADRs().numberOf("other")
			assert.False(t, ok)
		})
	})
}

func Test_isGenerated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物の置き場と拡張子を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isGenerated("docs/godoc/a.md"))
			assert.True(t, isGenerated("internal/a.sql.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手で書くファイルを生成物としない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isGenerated("docs/design/worker.md"))
		})
	})
}

func Test_hasAnyPrefix(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれかの接頭辞で始まれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasAnyPrefix("docs/a.md", []string{"pkg/", "docs/"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれでも始まらなければ偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasAnyPrefix("a/docs/", []string{"pkg/", "docs/"}))
		})
	})
}

func Test_isEligible(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本の文書とコードを対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isEligible("docs/design/worker.md"))
			assert.True(t, isEligible("internal/a.go"))
			assert.True(t, isEligible("a.yml"))
			assert.True(t, isEligible("a.mjs"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("テスト・生成物・契約の文書・対象外の拡張子を除く", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isEligible("scripts/a/rules.test.ts"))
			assert.False(t, isEligible("internal/a.gen.go"))
			assert.False(t, isEligible("database/gen/a.gen.sql"))
			assert.False(t, isEligible("AGENTS.md"))
			assert.False(t, isEligible("README"))
		})
	})
}

func Test_normalizeReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号だけの参照に題の綴りを補う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "前 "+knownADR+" ("+knownSlug+") 後", normalizeReferences("前 "+knownADR+" 後", knownADRs()))
		})

		t.Run("注釈を持つ参照を変えない", func(t *testing.T) {
			t.Parallel()

			source := knownADR + " (" + knownSlug + ")"
			assert.Equal(t, source, normalizeReferences(source, knownADRs()))
		})

		t.Run("改行や全角の空白を挟んだ注釈も、注釈として扱う", func(t *testing.T) {
			t.Parallel()

			source := knownADR + "\n(" + knownSlug + ") " + knownADR + "　(" + knownSlug + ")"
			assert.Equal(t, source, normalizeReferences(source, knownADRs()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い番号を変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, unknownADR, normalizeReferences(unknownADR, knownADRs()))
		})
	})
}

func Test_trimLeadingSpace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の空白だけを、全角も含めて落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a ", trimLeadingSpace(" \n　a "))
		})
	})
}

func Test_checkReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号と注釈が一致すれば指摘しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkReferences("a.md", knownADR+" ("+knownSlug+")", knownADRs()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い番号を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"a.md", unknownADR + " does not exist"}}, checkReferences("a.md", unknownADR, knownADRs()))
		})

		t.Run("注釈の食い違いを指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"a.md", knownADR + " must include (" + knownSlug + ")"}},
				checkReferences("a.md", knownADR+" (other)", knownADRs()))
		})

		t.Run("参照の直後に無い注釈を一致とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, checkReferences("a.md", knownADR+" と無関係な ("+knownSlug+")", knownADRs()), 1)
		})
	})
}

func Test_checkPathReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号どおりの綴りのパスを通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkPathReferences("a.md", "docs/"+adrDir+knownNumber+"-"+knownSlug+".md", knownADRs()))
		})

		t.Run("ADR を指さないパスを見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkPathReferences("a.md", "docs/design/0006-other.md", knownADRs()))
		})

		// doc-pair:begin
		t.Run("訳へのパスも同じ規則で通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkPathReferences("a.md", adrDir+knownNumber+"-"+knownSlug+".ja.md", knownADRs()))
		})
		// doc-pair:end
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号と綴りの食い違うリンク先を、正しい名前を添えて指摘する", func(t *testing.T) {
			t.Parallel()

			reference := adrDir + knownNumber + "-something-else.md"
			assert.Equal(t, []finding{{"a.md", reference + " must be " + knownNumber + "-" + knownSlug + ".md"}},
				checkPathReferences("a.md", "[x](../docs/"+reference+")", knownADRs()))
		})

		t.Run("無い番号のパスを指摘する", func(t *testing.T) {
			t.Parallel()

			reference := adrDir + "9999-nope.md"
			assert.Equal(t, []finding{{"a.md", unknownADR + " does not exist (referenced as " + reference + ")"}},
				checkPathReferences("a.md", reference, knownADRs()))
		})
	})
}

func Test_checkStructuredReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号と綴りの一致する要素を通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkStructuredReferences("a.yaml", structuredEntry(knownNumber, knownSlug), knownADRs()))
		})

		t.Run("ほかの種類の要素を見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkStructuredReferences("a.yaml", "- kind: readme\n  path: internal/domain/README.md\n", knownADRs()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要素の行番号を添えて指摘する", func(t *testing.T) {
			t.Parallel()

			findings := checkStructuredReferences("a.yaml", structuredEntry("0009", knownSlug), knownADRs())
			assert.Equal(t, []finding{{"a.yaml", "L2: slug " + knownSlug + ` is id "0006", not "0009"`}}, findings)
		})

		t.Run("綴りの無い要素を指摘する", func(t *testing.T) {
			t.Parallel()

			findings := checkStructuredReferences("a.yaml", "- kind: adr\n  id: \"0006\"\n", knownADRs())
			assert.Equal(t, []finding{{"a.yaml", "L1: kind: adr entry must carry both id and slug"}}, findings)
		})
	})
}

func Test_entryFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次の要素の手前で止める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"  id: 1"}, entryFields([]string{"  id: 1", "- kind: readme", "  slug: x"}, 2))
		})

		t.Run("浅い行と空行の手前で止める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"  id: 1"}, entryFields([]string{"  id: 1", "next:", "  slug: x"}, 2))
			assert.Equal(t, []string{"  id: 1"}, entryFields([]string{"  id: 1", "", "  slug: x"}, 2))
		})

		t.Run("ファイルの終わりまで読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"  id: 1"}, entryFields([]string{"  id: 1"}, 2))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決まった行数より先を読まない", func(t *testing.T) {
			t.Parallel()

			lines := []string{" a", " a", " a", " a", " a", " a", " slug: x"}
			assert.Len(t, entryFields(lines, 1), entrySpan)
		})
	})
}

func Test_firstMatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初に当たった行の値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "0001", firstMatch([]string{"x", "id: '0001'", "id: 0002"}, entryIDPattern))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たらなければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, firstMatch([]string{"id: 12"}, entryIDPattern))
		})
	})
}

func Test_structuredMismatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号と綴りが一致すれば何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, structuredMismatch(knownNumber, knownSlug, knownADRs()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どちらかが欠けていれば指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, structuredMismatch("", knownSlug, knownADRs()), "must carry both")
			assert.Contains(t, structuredMismatch(knownNumber, "", knownADRs()), "must carry both")
		})

		t.Run("綴りが別の番号のものなら、正しい番号を示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "slug "+knownSlug+` is id "0006", not "0009"`, structuredMismatch("0009", knownSlug, knownADRs()))
		})

		t.Run("番号だけが実在すれば、正しい綴りを示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `id "0006" is slug `+knownSlug+", not other", structuredMismatch(knownNumber, "other", knownADRs()))
		})

		t.Run("どちらも実在しなければ、そう示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `id "9999" and slug other both name no ADR`, structuredMismatch("9999", "other", knownADRs()))
		})
	})
}

func Test_checkDocRoutes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在する文書への経路を、理由と複数の並びも含めて通す", func(t *testing.T) {
			t.Parallel()

			present := map[string]bool{"docs/a.md": true, "docs/b.md": true}
			assert.Empty(t, checkDocRoutes("x/* = docs/a.md, docs/b.md # why\n", present))
		})

		t.Run("注釈・空行・左辺の無い行を経路として読まない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkDocRoutes("# a = docs/nope.md\n\n = docs/nope.md\nplain\n", nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い文書だけを行番号を添えて指摘する", func(t *testing.T) {
			t.Parallel()

			present := map[string]bool{"docs/a.md": true}
			assert.Equal(t, []finding{{docRoutesFile, "L2: routes to docs/gone.md, which does not exist"}},
				checkDocRoutes("x/* = docs/a.md\ny/* = docs/a.md, docs/gone.md # why\n", present))
		})
	})
}

func Test_checkHeading(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイル名と同じ番号の題を通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkHeading("docs/"+adrDir+"0001-a.md", "---\n---\n# "+"ADR-"+"0001: 題\n"))
		})

		t.Run("ADR の形でないファイルを見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkHeading("docs/adr/README.md", "# 索引\n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の違う題と、番号に続きのある題を指摘する", func(t *testing.T) {
			t.Parallel()

			expected := []finding{{"docs/" + adrDir + "0001-a.md", "ADR filename and H1 disagree"}}
			assert.Equal(t, expected, checkHeading("docs/"+adrDir+"0001-a.md", "# "+"ADR-"+"0002: 題\n"))
			assert.Equal(t, expected, checkHeading("docs/"+adrDir+"0001-a.md", "# "+"ADR-"+"00011: 題\n"))
		})
	})
}

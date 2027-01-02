package main

import (
	"maps"
	"path"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	soundCanonical   = "---\nname: a\n---\n# A\n## B\n"
	soundTranslation = "> SKILL.md の訳\n# あ\n## い\n"
)

func addLanguagePair(files fstest.MapFS) {
	for name := range maps.Clone(files) {
		if path.Base(name) == entryFile {
			files[path.Join(path.Dir(name), translationFile)] = &fstest.MapFile{Data: []byte("> SKILL.md の訳\n# 題\n")}
		}
	}
}

func Test_heading_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行番号・段・題を並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "L12 ## 題", (&heading{level: 2, text: "題", number: 12}).String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い見出しを、無いと示す", func(t *testing.T) {
			t.Parallel()

			var missing *heading
			assert.Equal(t, "（無し）", missing.String())
		})
	})
}

func Test_checkTranslationPair(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注記と見出しがそろえば通す", func(t *testing.T) {
			t.Parallel()

			translation := soundTranslation
			assert.Empty(t, checkTranslationPair("s/a/SKILL.md", soundCanonical, &translation))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("訳が無ければ、正本の側を指す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"s/a/SKILL.md", 1, "translation", "対訳 `SKILL.ja.md` がありません"}},
				checkTranslationPair("s/a/SKILL.md", soundCanonical, nil))
		})

		t.Run("訳の囲い・注記の欠け・見出しのずれを、訳の側を指してまとめて指摘する", func(t *testing.T) {
			t.Parallel()

			translation := "---\nname: a\n---\n# あ\n"
			findings := checkTranslationPair("s/a/SKILL.md", soundCanonical, &translation)
			require.Len(t, findings, 3)
			assert.Equal(t, "s/a/SKILL.ja.md", findings[0].file)
			assert.Contains(t, findings[0].message, "対訳に frontmatter があります")
			assert.Contains(t, findings[1].message, "翻訳注記")
			assert.Contains(t, findings[2].message, "見出し構造")
		})
	})
}

func Test_checkHeadingStructure(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("段の並びが同じなら、題の違いを通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkHeadingStructure("a", []heading{{1, "A", 1}}, []heading{{1, "あ", 3}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("段の違いを、訳の行番号で指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"a", 3, "translation", "見出し構造が canonical とずれています（1 番目 / canonical 1 見出し・対訳 1 見出し）\n" +
				"      canonical: L1 ## A\n      対訳:      L3 ### あ"}},
				checkHeadingStructure("a", []heading{{2, "A", 1}}, []heading{{3, "あ", 3}}))
		})

		t.Run("足りない見出しと余る見出しを指摘する", func(t *testing.T) {
			t.Parallel()

			short := checkHeadingStructure("a", []heading{{1, "A", 1}}, nil)
			long := checkHeadingStructure("a", nil, []heading{{1, "あ", 5}})
			require.Len(t, short, 1)
			require.Len(t, long, 1)
			assert.Equal(t, 1, short[0].line)
			assert.Contains(t, short[0].message, "対訳:      （無し）")
			assert.Equal(t, 5, long[0].line)
			assert.Contains(t, long[0].message, "canonical: （無し）")
		})
	})
}

func Test_headingAt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置の見出しを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, &heading{level: 1}, headingAt([]heading{{level: 1}}, 0))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置に無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, headingAt(nil, 0))
		})
	})
}

func Test_headings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の途中に別の改行の文字があれば、見出しとみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, headings("## 前半\u2028後半"))
			assert.Empty(t, headings("## 前半\r後半"))
		})

		t.Run("全角の空白で区切った見出しを受け取る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []heading{{level: 1, text: "A", number: 1}}, headings("#\u3000A"))
		})

		t.Run("フェンスの外の見出しを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []heading{{1, "A", 1}, {2, "B c", 5}}, headings("# A\n```sh\n# 注釈\n```\n##  B c  \n#x"))
		})
	})
}

func Test_hasTranslationNote(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の空でない行が、正本を指す引用なら真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasTranslationNote("\n> これは SKILL.md の翻訳です\n", "SKILL.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用でない行・正本を指さない引用・空のファイルを、注記とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasTranslationNote("SKILL.md の翻訳です\n> SKILL.md", "SKILL.md"))
			assert.False(t, hasTranslationNote("> 翻訳です", "SKILL.md"))
			assert.False(t, hasTranslationNote("", "SKILL.md"))
		})
	})
}

func Test_isTranslation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("訳の名前を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isTranslation("a/SKILL.ja.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本を訳としない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isTranslation("a/SKILL.md"))
		})
	})
}

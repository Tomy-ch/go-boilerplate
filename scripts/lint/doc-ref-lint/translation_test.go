package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_checkTranslations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本と訳がそろい、除外の置き場も使われていれば指摘しない", func(t *testing.T) {
			t.Parallel()

			files := []string{"docs/a.md", "docs/a.ja.md", "docs/spec/x.md", "pkg/a/README.md", "pkg/a/README.ja.md"}
			assert.Empty(t, checkTranslations(files))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("4 種類の指摘をまとめて返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{
				{"pkg/a/README.md", "missing README.ja.md"},
				{"docs/a.md", "missing docs/a.ja.md"},
				{"docs/b.ja.md", "orphan translation for docs/b.md"},
				{"docs/spec/", "stale translation exclusion"},
			}, checkTranslations([]string{"pkg/a/README.md", "docs/a.md", "docs/b.ja.md"}))
		})
	})
}

func Test_checkLayerReadmes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("層の README 以外を見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkLayerReadmes([]string{"scripts/README.md", "internal/README.md", "internal/a/NOTES.md"}, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("訳の無い層の README を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"internal/a/README.md", "missing README.ja.md"}},
				checkLayerReadmes([]string{"internal/a/README.md"}, nil))
		})
	})
}

func Test_checkMissingTranslations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("訳のある正本を通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkMissingTranslations([]string{"docs/a.md"}, map[string]bool{"docs/a.ja.md": true}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("訳の無い正本を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"docs/a.md", "missing docs/a.ja.md"}}, checkMissingTranslations([]string{"docs/a.md"}, nil))
		})
	})
}

func Test_checkOrphanTranslations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本のある訳と、対象外の訳を通す", func(t *testing.T) {
			t.Parallel()

			files := []string{"docs/a.ja.md", "docs/" + adrDir + "0001-a.ja.md", "docs/godoc/a.ja.md", "pkg/a.ja.md", "docs/a.md"}
			assert.Empty(t, checkOrphanTranslations(files, map[string]bool{"docs/a.md": true}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本の無い訳を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"docs/a.ja.md", "orphan translation for docs/a.md"}},
				checkOrphanTranslations([]string{"docs/a.ja.md"}, nil))
		})

		t.Run("訳を置かない領域の訳を、正本があっても指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, checkOrphanTranslations([]string{"docs/spec/a.ja.md"}, map[string]bool{"docs/spec/a.md": true}), 1)
		})
	})
}

func Test_checkTranslationExclusions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての除外が理由を持ち、使われていれば指摘しない", func(t *testing.T) {
			t.Parallel()

			for _, exclusion := range translationExclusions {
				assert.NotEmpty(t, exclusion.reason, exclusion.prefix)
			}
			assert.Empty(t, checkTranslationExclusions([]string{"docs/spec/domain/user.md"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の無くなった除外を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"docs/spec/", "stale translation exclusion"}}, checkTranslationExclusions(nil))
		})
	})
}

func Test_expectedTranslation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書の隣の訳を返す", func(t *testing.T) {
			t.Parallel()

			translation, ok := expectedTranslation("docs/design/worker.md")
			assert.True(t, ok)
			assert.Equal(t, "docs/design/worker.ja.md", translation)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書の置き場の外と、Markdown の正本でないものを対象にしない", func(t *testing.T) {
			t.Parallel()

			_, outside := expectedTranslation("internal/README.md")
			_, text := expectedTranslation("docs/design/worker.txt")
			_, translation := expectedTranslation("docs/design/worker.ja.md")
			assert.False(t, outside)
			assert.False(t, text)
			assert.False(t, translation)
		})

		t.Run("ADR・生成物・除外した領域を対象にしない", func(t *testing.T) {
			t.Parallel()

			_, adr := expectedTranslation("docs/" + adrDir + "0001-a.md")
			_, generated := expectedTranslation("docs/godoc/a.md")
			_, excluded := expectedTranslation("docs/spec/domain/user.md")
			assert.False(t, adr)
			assert.False(t, generated)
			assert.False(t, excluded)
		})
	})
}

func Test_isTranslationExcluded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外した領域を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isTranslationExcluded("docs/spec/domain/user.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外していない領域を除外としない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isTranslationExcluded("docs/design/worker.md"))
		})
	})
}

func Test_toTranslation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拡張子の前に言語を挟む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a/README.ja.md", toTranslation("a/README.md"))
		})
	})
}

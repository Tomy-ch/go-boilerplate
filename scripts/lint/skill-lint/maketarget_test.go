package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_newMakeTargetIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数の内容を 1 つの索引にまとめる", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{".PHONY: gen-api ## 生成\ngen-api: dep\n\techo: hi\n", "ai-%:\nOUT := docs\n"})
			assert.Equal(t, map[string]bool{"gen-api": true}, index.exact)
			assert.True(t, index.quietWrapper)
			assert.Empty(t, index.patterns)
		})
	})
}

func Test_declaredTargets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言と規則の行から名前を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b"}, declaredTargets(".PHONY: a b ## 説明"))
			assert.Equal(t, []string{"a", "b"}, declaredTargets("a b: dep"))
			assert.Equal(t, []string{"a"}, declaredTargets("a:"))
		})

		t.Run("名前に使う記号を受け取る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a_1.%+/b-c"}, declaredTargets("a_1.%+/b-c: dep"))
		})

		t.Run("U+FEFF と全角の空白で名前を区切る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b", "c"}, declaredTargets(".PHONY: a\uFEFFb\u3000c"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変数の代入・レシピ・注釈から名前を取り出さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, declaredTargets("OUT := docs"))
			assert.Empty(t, declaredTargets("\techo: hi"))
			assert.Empty(t, declaredTargets("# a: b"))
		})
	})
}

func Test_makeTargetIndex_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前・型・静かな包みを分けて持つ", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex(nil)
			index.add("lint")
			index.add("db.up-%")
			index.add("ai-%")
			assert.Equal(t, map[string]bool{"lint": true}, index.exact)
			require.Len(t, index.patterns, 1)
			assert.Equal(t, "db.up-.+", index.patterns[0].declared)
			assert.Equal(t, `^db\.up-.+$`, index.patterns[0].pattern.String())
			assert.True(t, index.quietWrapper)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("点で始まる特別な名前を持たない", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex(nil)
			index.add(".SILENT")
			assert.Empty(t, index.exact)
		})
	})
}

func Test_makeTargetIndex_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("波括弧の並びは、すべて実在して初めて実在とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, newMakeTargetIndex([]string{".PHONY: gen-api gen-query"}).exists("gen-{api,query}"))
		})

		t.Run("静かな包みの内側の名前・型・印を見る", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"ai-%:\nlint:\nnew-migrate-%:\ngen-api:\ngen-query:"})
			assert.True(t, index.exists("ai-lint"))
			assert.True(t, index.exists("ai-new-migrate-example"))
			assert.True(t, index.exists("ai-gen-<kind>"))
			assert.True(t, index.exists("ai-gen-{api,query}"))
		})

		t.Run("包みとは別に宣言した名前も見る", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"ai-%:\nai-review:\nai-project-%:"})
			assert.True(t, index.exists("ai-review"))
			assert.True(t, index.exists("ai-project-setup"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("波括弧の 1 つでも欠ければ実在とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, newMakeTargetIndex([]string{".PHONY: gen-api"}).exists("gen-{api,query}"))
		})

		t.Run("包みの内側に無い名前と、二重の包みを受け取らない", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"ai-%:\nlint:\ngen-api:"})
			assert.False(t, index.exists("ai-absent-target"))
			assert.False(t, index.exists("ai-ai-lint"))
			assert.False(t, index.exists("ai-absent-<name>"))
			assert.False(t, index.exists("ai-gen-{api,query}"))
		})

		t.Run("包みが宣言されていなければ補わない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, newMakeTargetIndex([]string{"lint:"}).exists("ai-lint"))
		})
	})
}

func Test_makeTargetIndex_matches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前と型に当たる", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"lint:\ndb-migrate-up-%:"})
			assert.True(t, index.matches("lint"))
			assert.True(t, index.matches("db-migrate-up-local"))
		})

		t.Run("参照の側の印は、名前と型のどちらに当たってもよい", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"gen-bundle-oapi:\ndb-migrate-up-%:"})
			assert.True(t, index.matches("gen-*-oapi"))
			assert.True(t, index.matches("db-migrate-*"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の側の記号に、参照の側の印を当てない", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{".PHONY: a^b%c x$y-% v\\w%"})
			assert.False(t, index.matches("a<name>b*c"))
			assert.False(t, index.matches("x<name>y-*"))
			assert.False(t, index.matches("v<name>w*"))
			assert.True(t, index.matches("a^b1c"))
		})

		t.Run("無い名前と、どれにも当たらない印を受け取らない", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"lint:\ndb-migrate-up-%:"})
			assert.False(t, index.matches("ghost"))
			assert.False(t, index.matches("ghost-*"))
		})
	})
}

func Test_makeTargetsIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オプションを飛ばして名前を並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"go-lint", "test"}, makeTargetsIn("make -s go-lint test"))
		})

		t.Run("名前に使う記号と、置き換える印を含む名前を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a-<n>", "b-{c,d}", "e-*", "f_%.g/h1"}, makeTargetsIn("make a-<n> b-{c,d} e-* f_%.g/h1"))
		})

		t.Run("U+FEFF と全角の空白で名前を区切る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b"}, makeTargetsIn("make\uFEFFa\u3000b"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("代入とシェルの記号から後を名前とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"db-init"}, makeTargetsIn("make db-init DB=local x"))
			assert.Equal(t, []string{"go-lint"}, makeTargetsIn("make go-lint 2>&1"))
		})

		t.Run("make の呼び出しでないものを見ない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, makeTargetsIn("go test ./..."))
			assert.Empty(t, makeTargetsIn("makefile"))
		})
	})
}

func Test_makeTargetIndex_names(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("段数付きの規則も宣言の名前のまま、重ねずに名前の順に並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "b-%", "c"}, newMakeTargetIndex([]string{".PHONY: b-%\nc:\nb-%:\na:\nai-%:\n"}).names())
		})
	})
}

func Test_makeTargetIndex_forms(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("静かに走らせる規則が在る時だけ、その名前を添える", func(t *testing.T) {
			t.Parallel()

			index := newMakeTargetIndex([]string{"ai-%:\n"})
			assert.Equal(t, []string{"a", "ai-a"}, index.forms("a"))
			assert.Equal(t, []string{"ai-a"}, index.forms("ai-a"))
			assert.Equal(t, []string{"a"}, newMakeTargetIndex(nil).forms("a"))
		})
	})
}

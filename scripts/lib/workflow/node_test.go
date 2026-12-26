package workflow

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// document は、lines を 1 つの YAML の文書として読んだ全体を返す。
func document(t *testing.T, lines ...string) Node {
	t.Helper()

	root, err := parseDocument(strings.Join(lines, "\n"))
	require.NoError(t, err)

	return root
}

func texts(nodes []Node) []string {
	got := make([]string, 0, len(nodes))
	for _, node := range nodes {
		got = append(got, node.Text())
	}

	return got
}

func Test_parseDocument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書の全体を返す", func(t *testing.T) {
			t.Parallel()

			got, err := parseDocument("a: 1\nb: 2\n")

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b"}, got.Names())
		})

		t.Run("改行が CRLF でも読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseDocument("a: 1\r\nb: 2\r\n")

			require.NoError(t, err)
			assert.Equal(t, "1", got.Field("a").Text())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空のファイルを、中身の無い定義と見なさず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseDocument("")

			require.ErrorIs(t, err, errDocuments)
		})

		t.Run("2 つ目の文書を黙って捨てず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseDocument("a: 1\n---\nb: 2\n")

			require.ErrorIs(t, err, errDocuments)
		})

		t.Run("構文が壊れていれば、場所を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseDocument("a: [\n")

			require.ErrorContains(t, err, "parse: yaml: line ")
		})

		t.Run("2 つ目の文書の構文の誤りを、文書の数の誤りとして報告しない", func(t *testing.T) {
			t.Parallel()

			_, err := parseDocument("a: 1\n---\nb: [\n")

			require.ErrorContains(t, err, "parse: yaml: line ")
			require.NotErrorIs(t, err, errDocuments)
		})

		t.Run("同じキーが 2 つあれば、片方を選ばず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseDocument("a: 1\na: 2\n")

			var mismatch *yaml.TypeError
			require.ErrorAs(t, err, &mismatch)
			require.ErrorContains(t, err, "already defined")
		})

		t.Run("GitHub が展開しない `<<` があれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseDocument("a: &x\n  b: 1\nc:\n  <<: *x\n")

			require.ErrorIs(t, err, errMergeKey)
		})
	})
}

func Test_newNode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値と、その行を持つ", func(t *testing.T) {
			t.Parallel()

			got := newNode(&yaml.Node{Kind: yaml.ScalarNode, Value: "x", Line: 3})

			assert.Equal(t, 3, got.Line)
			assert.Equal(t, "x", got.Text())
		})

		t.Run("別名は、指す先の値にする", func(t *testing.T) {
			t.Parallel()

			target := &yaml.Node{Kind: yaml.ScalarNode, Value: "x", Line: 3}
			got := newNode(&yaml.Node{Kind: yaml.AliasNode, Alias: target, Line: 9})

			assert.Equal(t, 3, got.Line)
			assert.Equal(t, "x", got.Text())
		})
	})
}

func Test_Node_Exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値があれば true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, document(t, "a: 1").Field("a").Exists())
		})

		t.Run("空の文字列も、書かれた値と見なす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, document(t, "a: ''").Field("a").Exists())
		})

		t.Run("キーだけで値が無ければ false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, document(t, "a: # 未定").Field("a").Exists())
		})

		t.Run("キーが無ければ false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, document(t, "a: 1").Field("b").Exists())
		})
	})
}

func Test_Node_Text(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符と行末コメントを除いた値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "x # y", document(t, "a: 'x # y' # z").Field("a").Text())
		})

		t.Run("折り返した値を 1 つにつないで返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "x y", document(t, "a: >-", "  x", "  y").Field("a").Text())
		})

		t.Run("数や真偽値も、書かれたままの文字列で返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "2026.10", document(t, "a: 2026.10").Field("a").Text())
		})

		t.Run("値が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, document(t, "a: ~").Field("a").Text())
		})

		t.Run("マップなら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, document(t, "a: 1").Text())
		})
	})
}

func Test_Node_Field(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーの行と一緒に値を返す", func(t *testing.T) {
			t.Parallel()

			got := document(t, "x: 0", "a:", "  1").Field("a")

			assert.Equal(t, 2, got.Line)
			assert.Equal(t, "1", got.Text())
		})

		t.Run("値の無いキーでも行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 2, document(t, "x: 0", "a:").Field("a").Line)
		})

		t.Run("引用符付きのキーと、波括弧で書いたマップも読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "1", document(t, `"a": {b: 1}`).Field("a").Field("b").Text())
		})

		t.Run("別名が指すマップの中も読む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "1", document(t, "x: &x {b: 1}", "a: *x").Field("a").Field("b").Text())
		})

		t.Run("キーが無ければゼロ値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, Node{}, document(t, "a: 1").Field("b"))
		})

		t.Run("マップでなければゼロ値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, Node{}, document(t, "a: 1").Field("a").Field("b"))
		})
	})
}

func Test_Node_Names(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップならキーを書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"b", "a"}, document(t, "b: 1", "a: 2").Names())
		})

		t.Run("列なら要素を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"b", "a"}, document(t, "[b, a]").Names())
		})

		t.Run("単独の値ならその値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a"}, document(t, "a").Names())
		})

		t.Run("値が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, Node{}.Names())
		})
	})
}

func Test_Node_Scalars(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("深さによらず、キーも含めて書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			got := document(t, "a:", "  - b: 1", "  - 2").Scalars()

			assert.Equal(t, []string{"a", "b", "1", "2"}, texts(got))
		})

		t.Run("別名が指す先の値も返す", func(t *testing.T) {
			t.Parallel()

			got := document(t, "x: &x [1]", "a: *x").Field("a").Scalars()

			assert.Equal(t, []string{"1"}, texts(got))
		})

		t.Run("値が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, Node{}.Scalars())
		})
	})
}

func Test_Node_LineOf(t *testing.T) {
	t.Parallel()

	word := regexp.MustCompile("hit")
	lineOf := func(t *testing.T, nth int, lines ...string) int {
		t.Helper()

		return document(t, lines...).Field("hit").LineOf(lines, word, nth)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーに当たる語を数えず、値の行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 2, lineOf(t, 0, "hit:", "  hit"))
		})

		t.Run("値より前が ASCII でない行でも、値の始まりから数える", func(t *testing.T) {
			t.Parallel()

			lines := []string{"{日本語hit: 1, hit: x", "  hit}"}

			assert.Equal(t, 2, document(t, lines...).Field("hit").LineOf(lines, word, 0))
		})

		t.Run("そのまま書いた複数行の値の、何行目かを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 5, lineOf(t, 1, "hit: |", "  hit", "", "  x", "  hit"))
		})

		t.Run("折り返した値でも、元の行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 3, lineOf(t, 0, "hit: >-", "  x", "  hit"))
		})

		t.Run("`|` の行のコメントにある語を数えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 2, lineOf(t, 0, "hit: | # hit", "  hit"))
		})

		t.Run("元の行に同じつづりが無ければ、値が始まる行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 1, lineOf(t, 0, `hit: "\x68it"`))
		})
	})
}

func Test_Node_entries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーと値の組を書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			got := document(t, "b: 1", "a: 2").entries()

			require.Len(t, got, 2)
			assert.Equal(t, []string{"b", "1"}, []string{got[0].key.Text(), got[0].value.Text()})
			assert.Equal(t, []string{"a", "2"}, []string{got[1].key.Text(), got[1].value.Text()})
		})

		t.Run("空のマップを、マップでない値と区別する", func(t *testing.T) {
			t.Parallel()

			assert.NotNil(t, document(t, "{}").entries())
			assert.Nil(t, document(t, "[]").entries())
		})

		t.Run("値が無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, Node{}.entries())
		})
	})
}

func Test_Node_items(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要素を書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"b", "a"}, texts(document(t, "- b", "- a").items()))
		})

		t.Run("空の列を、列でない値と区別する", func(t *testing.T) {
			t.Parallel()

			assert.NotNil(t, document(t, "[]").items())
			assert.Nil(t, document(t, "{}").items())
		})

		t.Run("値が無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, Node{}.items())
		})
	})
}

func Test_Node_hasMergeKey(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の無い `<<` を見つける", func(t *testing.T) {
			t.Parallel()

			var parsed yaml.Node
			require.NoError(t, yaml.Unmarshal([]byte("a:\n  <<: {b: 1}\n"), &parsed))

			assert.True(t, newNode(&parsed).hasMergeKey())
		})

		t.Run("引用符付きの `<<` は、ただの文字列と見なす", func(t *testing.T) {
			t.Parallel()

			assert.False(t, document(t, `"<<": 1`).hasMergeKey())
		})
	})
}

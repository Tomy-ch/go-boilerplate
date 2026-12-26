package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func nodeOf(t *testing.T, body string) *yaml.Node {
	t.Helper()

	node, err := decodeDocument([]byte(body))
	require.NoError(t, err)

	return node
}

func Test_decodeDocument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書の根を返す", func(t *testing.T) {
			t.Parallel()

			node, err := decodeDocument([]byte("adr: []\n"))

			require.NoError(t, err)
			assert.Equal(t, yaml.MappingNode, node.Kind)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := decodeDocument(nil)

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "中身がありません")
		})

		t.Run("YAML として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := decodeDocument([]byte("a: [\n"))

			require.ErrorContains(t, err, "parse manifest")
		})

		t.Run("文書が 2 つあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := decodeDocument([]byte("a: 1\n---\nb: 2\n"))

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "2 つ以上")
		})

		t.Run("2 つ目の文書が壊れていれば、文書の数でなく構文の誤りとして失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := decodeDocument([]byte("a: 1\n---\nb: [\n"))

			require.ErrorContains(t, err, "parse manifest: yaml: line ")
			require.NotErrorIs(t, err, errManifestShape)
		})
	})
}

func Test_resolved(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名なら、指している先を返す", func(t *testing.T) {
			t.Parallel()

			fields, err := mappingOf(nodeOf(t, "a: &x value\nb: *x\n"), "m")

			require.NoError(t, err)
			assert.Equal(t, "value", resolved(find(fields, "b")).Value)
		})

		t.Run("別名でなければ、そのまま返す", func(t *testing.T) {
			t.Parallel()

			node := nodeOf(t, "value\n")

			assert.Same(t, node, resolved(node))
		})
	})
}

func Test_shapeError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("場所と行番号を添える", func(t *testing.T) {
			t.Parallel()

			err := shapeError(&yaml.Node{Line: 3}, "adr[0]", "は配列である必要があります")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "adr[0]（3 行目）は配列である必要があります")
		})
	})
}

func Test_mappingOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("項目を書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			fields, err := mappingOf(nodeOf(t, "b: 1\na: 2\n"), "m")

			require.NoError(t, err)
			require.Len(t, fields, 2)
			assert.Equal(t, []string{"b", "a"}, []string{fields[0].key, fields[1].key})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マップでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := mappingOf(nodeOf(t, "[a]\n"), "m")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "m（1 行目）はマップ")
		})

		t.Run("キーがマップなら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := mappingOf(nodeOf(t, "{a: 1}: b\n"), "m")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "キーは文字列")
		})

		t.Run("取り込みのキーは、黙って捨てずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := mappingOf(nodeOf(t, "a: &x {k: 1}\nb:\n  <<: *x\n").Content[3], "m")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "キーは文字列")
		})

		t.Run("同じキーが 2 つあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := mappingOf(nodeOf(t, "a: 1\na: 2\n"), "m")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "同じキーが 2 つあります: a")
		})
	})
}

func Test_find(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーの値を返す", func(t *testing.T) {
			t.Parallel()

			value := &yaml.Node{Value: "1"}

			assert.Same(t, value, find([]field{{key: "a"}, {key: "b", value: value}}, "b"))
		})

		t.Run("無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, find([]field{{key: "a", value: &yaml.Node{}}}, "b"))
		})
	})
}

func Test_sequenceOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要素を順に返す", func(t *testing.T) {
			t.Parallel()

			items, err := sequenceOf(nodeOf(t, "[a, b]\n"), "list")

			require.NoError(t, err)
			require.Len(t, items, 2)
			assert.Equal(t, []string{"a", "b"}, []string{items[0].Value, items[1].Value})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := sequenceOf(nodeOf(t, "a\n"), "list")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "list（1 行目）は配列")
		})
	})
}

func Test_stringOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列を返す", func(t *testing.T) {
			t.Parallel()

			value, err := stringOf(nodeOf(t, "docs/a.md\n"), "src")

			require.NoError(t, err)
			assert.Equal(t, "docs/a.md", value)
		})

		t.Run("引用符で囲んだ数は文字列として返す", func(t *testing.T) {
			t.Parallel()

			value, err := stringOf(nodeOf(t, "'1'\n"), "title")

			require.NoError(t, err)
			assert.Equal(t, "1", value)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := stringOf(nodeOf(t, "1\n"), "title")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "title（1 行目）は文字列")
		})

		t.Run("配列なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := stringOf(nodeOf(t, "[a]\n"), "title")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "は文字列")
		})
	})
}

func Test_boolOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("真偽を返す", func(t *testing.T) {
			t.Parallel()

			yes, err := boolOf(nodeOf(t, "true\n"), "flag")
			require.NoError(t, err)
			no, err := boolOf(nodeOf(t, "false\n"), "flag")
			require.NoError(t, err)

			assert.True(t, yes)
			assert.False(t, no)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := boolOf(nodeOf(t, "'true'\n"), "flag")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "flag（1 行目）は true か false")
		})
	})
}

func Test_stringsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の列を返す", func(t *testing.T) {
			t.Parallel()

			values, err := stringsOf(nodeOf(t, "[b, a]\n"), "ids")

			require.NoError(t, err)
			assert.Equal(t, []string{"b", "a"}, values)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := stringsOf(nodeOf(t, "a\n"), "ids")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "は配列")
		})

		t.Run("要素が文字列でなければ、何番目かを添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := stringsOf(nodeOf(t, "[a, 1]\n"), "ids")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "ids[1]")
		})
	})
}

func Test_requiredString(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれた値を返す", func(t *testing.T) {
			t.Parallel()

			node := nodeOf(t, "src: a.md\n")
			fields, err := mappingOf(node, "adr[0]")
			require.NoError(t, err)

			value, err := requiredString(node, fields, "src", "adr[0]")

			require.NoError(t, err)
			assert.Equal(t, "a.md", value)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれていなければ、欠けた項目を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := requiredString(&yaml.Node{Line: 2}, nil, "src", "adr[0]")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "adr[0]（2 行目）に src がありません")
		})

		t.Run("文字列でなければ、項目の名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := requiredString(&yaml.Node{}, []field{{key: "src", value: nodeOf(t, "1\n")}}, "src", "adr[0]")

			require.ErrorIs(t, err, errManifestShape)
			require.ErrorContains(t, err, "adr[0].src")
		})
	})
}

func Test_indexed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何番目かを添える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "adr[2]", indexed("adr", 2))
		})
	})
}

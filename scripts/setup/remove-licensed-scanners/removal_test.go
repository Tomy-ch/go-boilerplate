package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_declarationError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した文をそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "文", (&declarationError{reason: errMissingDeclaration, message: "文"}).Error())
		})
	})
}

func Test_declarationError_Unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("食い違いの種類を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, errMalformedHeading, (&declarationError{reason: errMalformedHeading}).Unwrap())
		})
	})
}

func Test_edits_apply(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("節、行、語句を取り除く", func(t *testing.T) {
			t.Parallel()

			declared := edits{file: "a.md", headings: []string{"## B"}, blocks: []string{"行\n"}, fragments: []string{"、語", "、語"}}

			result, err := declared.apply("行\n残る、語、語\n## B\nb\n## C\n")

			require.NoError(t, err)
			assert.Equal(t, "残る\n## C\n", result)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言した見出しが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := edits{file: "a.md", headings: []string{"## B"}}.apply("本文\n")

			require.ErrorIs(t, err, errMissingDeclaration)
			require.ErrorContains(t, err, "a.md: 宣言した見出しが")
		})

		t.Run("宣言した行が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := edits{file: "a.md", blocks: []string{"行\n"}}.apply("本文\n")

			require.ErrorIs(t, err, errMissingDeclaration)
			require.ErrorContains(t, err, "a.md: 宣言した行が")
		})

		t.Run("宣言した語句が、宣言の数より少なければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := edits{file: "a.md", fragments: []string{" 語", " 語"}}.apply("残る 語\n")

			require.ErrorIs(t, err, errMissingDeclaration)
			require.ErrorContains(t, err, "a.md: 宣言した語句が")
		})
	})
}

func Test_edits_removals(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("節、行、語句の順に、宣言 1 つにつき 1 つを返す", func(t *testing.T) {
			t.Parallel()

			content := "行\n残る、語\n## B\nb\n## C\n"
			removals := edits{headings: []string{"## B"}, blocks: []string{"行\n"}, fragments: []string{"、語"}}.removals()
			results := make([]string, 0, len(removals))

			for _, remove := range removals {
				next, err := remove(content)
				require.NoError(t, err)

				content = next
				results = append(results, content)
			}

			assert.Equal(t, []string{"行\n残る、語\n## C\n", "残る、語\n## C\n", "残る\n## C\n"}, results)
		})
	})
}

func Test_edits_try(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在る宣言だけを取り除き、無かった数と最初の 1 つを返す", func(t *testing.T) {
			t.Parallel()

			result, err := edits{file: "a.md", blocks: []string{"無い 1\n", "行\n", "無い 2\n"}}.try("行\n残る\n")

			require.NoError(t, err)
			assert.Equal(t, "残る\n", result.content)
			assert.Equal(t, 3, result.declared)
			assert.Equal(t, 2, result.missed)
			require.ErrorContains(t, result.firstMissing, "無い 1")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言が見出しの形でなければ、無い宣言として数えずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := edits{file: "a.md", headings: []string{"本文"}}.try("本文\n")

			require.ErrorIs(t, err, errMalformedHeading)
		})
	})
}

func Test_edits_applyUnlessRemoved(t *testing.T) {
	t.Parallel()

	declared := edits{file: "a.md", blocks: []string{"行 1\n", "行 2\n"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて在れば取り除く", func(t *testing.T) {
			t.Parallel()

			result, err := declared.applyUnlessRemoved("行 1\n行 2\n残る\n")

			require.NoError(t, err)
			assert.Equal(t, "残る\n", result)
		})

		t.Run("どれも無ければ、本文を変えない", func(t *testing.T) {
			t.Parallel()

			result, err := declared.applyUnlessRemoved("残る\n")

			require.NoError(t, err)
			assert.Equal(t, "残る\n", result)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一部だけが無ければ、無い宣言を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := declared.applyUnlessRemoved("行 1\n残る\n")

			require.ErrorIs(t, err, errMissingDeclaration)
			require.ErrorContains(t, err, "行 2")
		})

		t.Run("宣言が見出しの形でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := edits{file: "a.md", headings: []string{"本文"}}.applyUnlessRemoved("本文\n")

			require.ErrorIs(t, err, errMalformedHeading)
		})
	})
}

func Test_withoutDeclared(t *testing.T) {
	t.Parallel()

	declared := []edits{{file: "a.md", blocks: []string{"行 a\n"}}, {file: "b.md", blocks: []string{"行 b\n"}}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての文書から取り除き、渡した本文は変えない", func(t *testing.T) {
			t.Parallel()

			docs := map[string]string{"a.md": "行 a\n残る\n", "b.md": "行 b\n", "c.md": "行 a\n"}

			result, err := withoutDeclared(docs, declared)

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a.md": "残る\n", "b.md": "", "c.md": "行 a\n"}, result)
			assert.Equal(t, "行 a\n残る\n", docs["a.md"])
		})

		t.Run("どの文書にも宣言が無ければ、本文を変えない", func(t *testing.T) {
			t.Parallel()

			docs := map[string]string{"a.md": "残る\n", "b.md": "残る\n"}

			result, err := withoutDeclared(docs, declared)

			require.NoError(t, err)
			assert.Equal(t, docs, result)
		})

		t.Run("無い文書への宣言は数えない", func(t *testing.T) {
			t.Parallel()

			result, err := withoutDeclared(map[string]string{"a.md": "行 a\n"}, declared)

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a.md": ""}, result)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つの文書だけから宣言が消えていれば、無い宣言を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := withoutDeclared(map[string]string{"a.md": "行 a\n", "b.md": "残る\n"}, declared)

			require.ErrorIs(t, err, errMissingDeclaration)
			require.ErrorContains(t, err, "b.md: 宣言した行が")
		})

		t.Run("宣言が見出しの形でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := withoutDeclared(map[string]string{"a.md": "本文\n"}, []edits{{file: "a.md", headings: []string{"本文"}}})

			require.ErrorIs(t, err, errMalformedHeading)
		})
	})
}

func Test_isPinReferenced(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれかの本文が使っていれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isPinReferenced("owner/repo@v8.2.1", []string{"", "      uses: owner/repo@abc # v8.2.1"}))
		})

		t.Run("サブパスを付けた参照も数える", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isPinReferenced("github/codeql-action@v4", []string{"uses: github/codeql-action/upload-sarif@abc"}))
		})

		t.Run("版に @ が在れば、最後の @ で分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isPinReferenced("owner/repo@v1@rc", []string{"uses: owner/repo@v1@abc"}))
			assert.False(t, isPinReferenced("owner/repo@v1@rc", []string{"uses: owner/repo@v2"}))
		})

		t.Run("キーに @ が無ければ、そのまま探す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isPinReferenced("owner/repo", []string{"uses: owner/repo@abc"}))
		})

		t.Run("使っている本文が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isPinReferenced("owner/repo@v1", []string{"uses: actions/checkout@abc", "owner/repo"}))
			assert.False(t, isPinReferenced("owner/repo@v1", nil))
		})
	})
}

func Test_removePins(t *testing.T) {
	t.Parallel()

	const lockfile = "# コメント\n\"actions/checkout@v7\" = \"aaa\"\n\"owner/repo@v8\" = \"bbb\"\n\"owner/repo@v9\" = \"ccc\"\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版まで一致するキーの行だけを取り除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				"# コメント\n\"actions/checkout@v7\" = \"aaa\"\n\"owner/repo@v9\" = \"ccc\"\n",
				removePins(lockfile, []string{"owner/repo@v8"}))
		})

		t.Run("当たるキーが無ければ、本文を変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, lockfile, removePins(lockfile, nil))
			assert.Equal(t, lockfile, removePins(lockfile, []string{"absent/action@v1"}))
		})
	})
}

func Test_removeExact(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の 1 か所だけを取り除く", func(t *testing.T) {
			t.Parallel()

			result, err := removeExact("a,b,b,c", ",b", "a.md", "語句")

			require.NoError(t, err)
			assert.Equal(t, "a,b,c", result)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文に無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeExact("abc", "zzz", "a.md", "語句")

			require.ErrorIs(t, err, errMissingDeclaration)
		})
	})
}

func Test_removeSection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ段の次の見出しの手前までを取り除く", func(t *testing.T) {
			t.Parallel()

			result, err := removeSection("## A\n\na\n\n#### 対象\n\n消える\n##### 下の段\n\n#### 次\n\n残る\n", "#### 対象", "a.md")

			require.NoError(t, err)
			assert.Equal(t, "## A\n\na\n\n#### 次\n\n残る\n", result)
		})

		t.Run("上の段の見出しでも止まる", func(t *testing.T) {
			t.Parallel()

			result, err := removeSection("#### 対象\n消える\n## 上\n残る\n", "#### 対象", "a.md")

			require.NoError(t, err)
			assert.Equal(t, "## 上\n残る\n", result)
		})

		t.Run("最後の節なら、本文の終わりまでを取り除く", func(t *testing.T) {
			t.Parallel()

			result, err := removeSection("## A\n\n#### 対象\n\n消える\n", "#### 対象", "a.md")

			require.NoError(t, err)
			assert.Equal(t, "## A\n", result)
		})

		t.Run("続く 2 節を取り除いても、区切りの空行が残る", func(t *testing.T) {
			t.Parallel()

			first, err := removeSection("本文\n\n#### A\n\na\n\n#### B\n\nb\n\n#### C\n", "#### A", "a.md")
			require.NoError(t, err)

			second, err := removeSection(first, "#### B", "a.md")

			require.NoError(t, err)
			assert.Equal(t, "本文\n\n#### C\n", second)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しが本文に無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeSection("## A\n", "#### 無い", "a.md")

			require.ErrorIs(t, err, errMissingDeclaration)
		})

		t.Run("宣言が見出しの形でなければ、同じ行が在っても失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeSection("本文\n", "本文", "a.md")

			require.ErrorIs(t, err, errMalformedHeading)
			require.EqualError(t, err, "a.md: 宣言した見出しが Markdown の見出しではありません: 本文")
		})
	})
}

func Test_headingLevel(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しの段を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 1, headingLevel("# A"))
			assert.Equal(t, 4, headingLevel("#### A"))
		})

		t.Run("見出しでなければ 0 を返す", func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, headingLevel("####A"))
			assert.Zero(t, headingLevel(" # A"))
			assert.Zero(t, headingLevel(""))
		})
	})
}

func Test_missing(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルと種類と、前後の空白を除いた宣言を文に含める", func(t *testing.T) {
			t.Parallel()

			err := missing("a.md", "行", "\n宣言\n")

			require.ErrorIs(t, err, errMissingDeclaration)
			require.EqualError(t, err, "a.md: 宣言した行が見つかりません（このファイルが変更された可能性があります）: 宣言")
		})

		t.Run("長い宣言は、80 文字までを文に含める", func(t *testing.T) {
			t.Parallel()

			message := missing("a.md", "行", strings.Repeat("あ", needleRunes)+"い").Error()

			assert.True(t, strings.HasSuffix(message, strings.Repeat("あ", needleRunes)))
		})
	})
}

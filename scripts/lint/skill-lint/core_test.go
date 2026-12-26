package main

import (
	"io/fs"
	"maps"
	"path"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ハッシュは実装を通さず、`printf '本文\n' | shasum -a 256` のように求めた値。
const (
	workerEntry     = ".claude/skills/cluster-worker/SKILL.md"
	workerReference = ".claude/skills/cluster-worker/references/git.md"

	body       = "本文\n"
	bodyHash   = "6b2676d80da84264c9c704f58ab4ba961651f6e4de14d639e54431c44fd5da8e"
	fronted    = "---\n前置き\n---\n足した本文\n"
	frontedSum = "18ff5fe063d808e0cc123b8fd5bfc4ea078f66041312c5647f6d47c6ab07794a"
)

func coreLine(file, hash string) string { return `"` + file + `" = "` + hash + "\"\n" }

func secondLineFindings(t *testing.T, second string) []finding {
	t.Helper()

	_, findings := parseCoreDeclaration(coreLine(workerEntry, bodyHash) + second)
	require.Len(t, findings, 1)
	assert.Equal(t, coreDeclaration, findings[0].file)
	assert.Equal(t, 2, findings[0].line)

	return findings
}

func addLanguagePair(files fstest.MapFS) {
	var declaration strings.Builder

	for name, file := range maps.Clone(files) {
		if path.Base(name) != entryFile {
			continue
		}

		files[path.Join(path.Dir(name), translationFile)] = &fstest.MapFile{Data: []byte("> SKILL.md の訳\n# 題\n")}

		if isCoreDocument(name) {
			declaration.WriteString(coreLine(name, coreHash(name, file.Data)))
		}
	}

	files[coreDeclaration] = &fstest.MapFile{Data: []byte(declaration.String())}
}

func Test_isCoreDocument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("共通のスキルの文書を数える", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isCoreDocument(workerEntry))
			assert.True(t, isCoreDocument(workerReference))
			assert.True(t, isCoreDocument(".claude/skills/cluster-bootstrap/SKILL.md"))
			assert.True(t, isCoreDocument(".claude/skills/cluster-lead/references/locale.md"))
			assert.True(t, isCoreDocument(".claude/skills/cluster-lead/references/my-local.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固有の文書・Markdown でないもの・訳を数えない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isCoreDocument(".claude/skills/cluster-lead/references/local.md"))
			assert.False(t, isCoreDocument(".claude/skills/cluster-lead/references/local-checks.md"))
			assert.False(t, isCoreDocument(".claude/skills/cluster-lead/scripts/run.sh"))
			assert.False(t, isCoreDocument(".claude/skills/cluster-lead/SKILL.ja.md"))
		})

		t.Run("ほかのスキルの文書を数えない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isCoreDocument(".claude/skills/commit/SKILL.md"))
			assert.False(t, isCoreDocument(".claude/skills/cluster-leader/SKILL.md"))
		})
	})
}

func Test_coreHash(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキルの入口は、前置きを除き、改行をそろえて求める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, bodyHash, coreHash(workerEntry, []byte(body)))
			assert.Equal(t, bodyHash, coreHash(workerEntry, []byte("---\nname: a\n---\n"+body)))
			assert.Equal(t, bodyHash, coreHash(workerEntry, []byte("---\r\nname: a\r\n---\r\n本文\r\n")))
		})

		t.Run("入口でない文書は、前置きの形でも全体で求める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, frontedSum, coreHash(workerReference, []byte(fronted)))
			assert.Equal(t, frontedSum, coreHash(".claude/skills/cluster-worker/references/SKILL.md", []byte(fronted)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字として読めないバイトの違いも区別する", func(t *testing.T) {
			t.Parallel()

			assert.NotEqual(t, coreHash(workerEntry, []byte{0xff}), coreHash(workerEntry, []byte{0xfe}))
		})
	})
}

func Test_withoutFrontmatter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文にある 2 つ目の区切りを残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a\n---\nb", string(withoutFrontmatter([]byte("---\n---\na\n---\nb"))))
		})

		t.Run("前置きを除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, body, string(withoutFrontmatter([]byte("---\nname: a\n---\n"+body))))
			assert.Equal(t, body, string(withoutFrontmatter([]byte("---\n---\n"+body))))
		})

		t.Run("前置きの無い本文をそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, body, string(withoutFrontmatter([]byte(body))))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じない前置きを本文として残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "---\nname: a\n", string(withoutFrontmatter([]byte("---\nname: a\n"))))
		})
	})
}

func Test_parseCoreDeclaration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注釈と空行を飛ばし、CRLF の行も読む", func(t *testing.T) {
			t.Parallel()

			declared, findings := parseCoreDeclaration("# 注釈\r\n\r\n\"" + workerEntry + "\" = \"" + bodyHash + "\"\r\n")
			assert.Empty(t, findings)
			assert.Equal(t, []coreHashEntry{{workerEntry, bodyHash}}, declared)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない行だけなら、その行だけを指摘する", func(t *testing.T) {
			t.Parallel()

			declared, findings := parseCoreDeclaration("壊れた行")
			assert.Empty(t, declared)
			require.Len(t, findings, 1)
			assert.Equal(t, 1, findings[0].line)
		})

		t.Run("1 件も無ければ、それを指摘する", func(t *testing.T) {
			t.Parallel()

			_, findings := parseCoreDeclaration("# 空\n")
			assert.Equal(t, []finding{{coreDeclaration, 1, coreRule, "共通の本文の宣言が 1 件もありません"}}, findings)
		})

		t.Run("決まった形でない行を、その行番号で指摘する", func(t *testing.T) {
			t.Parallel()

			secondLineFindings(t, "[sha256]")
			secondLineFindings(t, "壊れた行")
			secondLineFindings(t, `version = "`+bodyHash+`"`)
			secondLineFindings(t, `"a.md" = 1`)
			secondLineFindings(t, `"a.md" = "`+bodyHash+`" # 注釈`)
		})

		t.Run("ハッシュの桁・文字・大文字の誤りを、その行番号で指摘する", func(t *testing.T) {
			t.Parallel()

			secondLineFindings(t, coreLine("a.md", bodyHash[1:]))
			secondLineFindings(t, coreLine("a.md", "g"+bodyHash[1:]))
			secondLineFindings(t, coreLine("a.md", strings.ToUpper(bodyHash)))
		})

		t.Run("同じパスの 2 回目を指摘する", func(t *testing.T) {
			t.Parallel()

			findings := secondLineFindings(t, coreLine(workerEntry, bodyHash))
			assert.Equal(t, workerEntry+" は 2 回目の宣言です", findings[0].message)
		})
	})
}

func Test_declaresCore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言したパスを見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, declaresCore([]coreHashEntry{{"a.md", ""}}, "a.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無いパスを見分ける", func(t *testing.T) {
			t.Parallel()

			assert.False(t, declaresCore([]coreHashEntry{{"a.md", ""}}, "b.md"))
		})
	})
}

func Test_checkCore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての本文が宣言と一致すれば通す", func(t *testing.T) {
			t.Parallel()

			declaration := coreLine(workerEntry, bodyHash) + coreLine(workerReference, frontedSum)
			documents := []coreDocument{{workerEntry, []byte(body)}, {workerReference, []byte(fronted)}}
			assert.Empty(t, checkCore(documents, &declaration))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言が無ければ、本文があっても指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{coreDeclaration, 1, coreRule, "共通の本文の宣言がありません"}},
				checkCore([]coreDocument{{workerEntry, []byte(body)}}, nil))
		})

		t.Run("本文が 1 件も無ければ、宣言の有無とは別に指摘する", func(t *testing.T) {
			t.Parallel()

			findings := checkCore(nil, nil)
			assert.Equal(t, []finding{
				{coreDeclaration, 1, coreRule, "共通の本文が 1 件もありません（cluster-bootstrap / cluster-lead / cluster-worker）"},
				{coreDeclaration, 1, coreRule, "共通の本文の宣言がありません"},
			}, findings)
		})

		t.Run("読めない行があれば、それだけを指摘し、本文とは照らさない", func(t *testing.T) {
			t.Parallel()

			declaration := coreLine(workerEntry, bodyHash) + "[sha256]\n"
			findings := checkCore([]coreDocument{{workerEntry, []byte("違う本文")}}, &declaration)
			require.Len(t, findings, 1)
			assert.Contains(t, findings[0].message, "の形ではありません")
		})
	})
}

func Test_compareCore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一致する本文を通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, compareCore([]coreDocument{{workerEntry, []byte(body)}}, []coreHashEntry{{workerEntry, bodyHash}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う本文を、新しいハッシュを添えて指摘する", func(t *testing.T) {
			t.Parallel()

			findings := compareCore([]coreDocument{{workerEntry, []byte(body)}}, []coreHashEntry{{workerEntry, frontedSum}})
			require.Len(t, findings, 1)
			assert.Equal(t, workerEntry, findings[0].file)
			assert.Contains(t, findings[0].message, "ハッシュを "+bodyHash+" に更新")
		})

		t.Run("宣言に無い本文を、足す行を添えて指摘する", func(t *testing.T) {
			t.Parallel()

			findings := compareCore([]coreDocument{{workerEntry, []byte(body)}}, nil)
			require.Len(t, findings, 1)
			assert.Contains(t, findings[0].message, strings.TrimSpace(coreLine(workerEntry, bodyHash)))
		})

		t.Run("本文の無い宣言を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{coreDeclaration, 1, coreRule, workerEntry + " は共通の本文として存在しません"}},
				compareCore(nil, []coreHashEntry{{workerEntry, bodyHash}}))
		})
	})
}

func Test_inspectCore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("共通の本文だけを宣言と照らす", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			claude, err := repo.environment(claudeDir, isClaudeAgent)
			require.NoError(t, err)
			findings, err := inspectCore(repo, claude)
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文が 1 件も無ければ指摘する", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectCore(soundRepository(t), environment{})
			require.NoError(t, err)
			require.NotEmpty(t, findings)
			assert.Contains(t, findings[0].message, "共通の本文が 1 件もありません")
		})

		t.Run("本文か宣言を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspectCore(brokenRepository(t, workerEntry), environment{markdown: []string{workerEntry}})
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = inspectCore(brokenRepository(t, coreDeclaration), environment{})
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

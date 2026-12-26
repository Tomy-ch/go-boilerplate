package main

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func messages(findings []finding) []string {
	out := make([]string, 0, len(findings))
	for _, f := range findings {
		out = append(out, f.message)
	}

	return out
}

func Test_checkFrontmatter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須のキーがそろい、置き場の名前と一致すれば通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkFrontmatter("a/SKILL.md", "---\nname: demo\ndescription: d\n---\n", "demo"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲いが無ければ、それだけを指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{"a/SKILL.md", 1, "frontmatter", "frontmatter (`---` で囲まれたブロック) がありません"}},
				checkFrontmatter("a/SKILL.md", "# Demo", "demo"))
		})

		t.Run("欠けたキーと空の値を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"frontmatter に `name` がありません（または空です）",
				"frontmatter に `description` がありません（または空です）",
			}, messages(checkFrontmatter("a/SKILL.md", "---\ndescription:\n---\n", "demo")))
		})

		t.Run("欠けたキーと名前の食い違いを、両方とも指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"frontmatter に `description` がありません（または空です）",
				"frontmatter の `name: other` が配置名 `demo` と一致しません",
			}, messages(checkFrontmatter("a/SKILL.md", "---\nname: other\n---\n", "demo")))
		})

		t.Run("名前の食い違いを、両方の名前を挙げて指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"frontmatter の `name: other` が配置名 `demo` と一致しません"},
				messages(checkFrontmatter("a/SKILL.md", "---\nname: other\ndescription: d\n---\n", "demo")))
		})
	})
}

func Test_checkCodexSkillFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須のファイルがそろえば通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkCodexSkillFiles("s/a", true, true))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片方だけの欠けは、その片方だけを指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"`SKILL.md` がありません"}, messages(checkCodexSkillFiles("s/a", false, true)))
			assert.Equal(t, []string{"`agents/openai.yaml`（Codex UI メタデータ）がありません"}, messages(checkCodexSkillFiles("s/a", true, false)))
		})

		t.Run("欠けたファイルをそれぞれ指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{
				{"s/a", 1, "structure", "`SKILL.md` がありません"},
				{"s/a", 1, "structure", "`agents/openai.yaml`（Codex UI メタデータ）がありません"},
			}, checkCodexSkillFiles("s/a", false, false))
		})
	})
}

func Test_missingEntry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキルの置き場を指す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, finding{"s/a", 1, "structure", "`SKILL.md` がありません"}, missingEntry("s/a"))
		})
	})
}

func Test_checkSkillParity(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方の環境にそろっていれば通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkSkillParity([]string{"a"}, []string{"a"}, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方向の欠けを指摘する", func(t *testing.T) {
			t.Parallel()

			findings := checkSkillParity([]string{"a"}, []string{"b"}, nil)
			require.Len(t, findings, 2)
			assert.Equal(t, ".claude/skills/a", findings[0].file)
			assert.Contains(t, findings[0].message, "`.codex/skills/a/`")
			assert.Equal(t, ".codex/skills/b", findings[1].file)
			assert.Contains(t, findings[1].message, "`.claude/skills/b/`")
		})
	})
}

func Test_missingSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片側だけに置くと宣言したスキルを通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, missingSkills([]string{"a"}, nil, []declaredSkill{{"a", "理由"}}, "x", "y"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無い欠けを、直し方を添えて指摘する", func(t *testing.T) {
			t.Parallel()

			findings := missingSkills([]string{"a", "b"}, []string{"b"}, nil, "x", "y")
			require.Len(t, findings, 1)
			assert.Equal(t, "x/a", findings[0].file)
			assert.Equal(t, "cross-env", findings[0].rule)
			assert.Contains(t, findings[0].message, "sync-ai")
			assert.Contains(t, findings[0].message, allowlistFile)
		})
	})
}

func Test_checkAgentParity(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方の環境にそろっていれば通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkAgentParity([]string{"a"}, []string{"a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境ごとの拡張子で、両方向の欠けを指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{
				{".claude/agents/a.md", 1, "cross-env", "対応する `.codex/agents/a.toml` がありません"},
				{".codex/agents/b.toml", 1, "cross-env", "対応する `.claude/agents/b.md` がありません"},
			}, checkAgentParity([]string{"a"}, []string{"b"}))
		})
	})
}

func Test_missingAgent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応する相手のファイルを示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, finding{"a.md", 1, "cross-env", "対応する `a.toml` がありません"}, missingAgent("a.md", "a.toml"))
		})
	})
}

func Test_checkAllowlist(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片側だけにあり、理由のある登録を通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkAllowlist([]string{"a"}, []string{"b"}, []declaredSkill{{"a", "理由"}, {"b", "理由"}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("理由の無い登録を指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{{allowlistFile, 1, "cross-env", "`platformOnlySkills` の `a` に理由がありません（理由なしの片側運用は認めません）"}},
				checkAllowlist([]string{"a"}, nil, []declaredSkill{{"a", "  "}}))
		})

		t.Run("両方の環境にある登録と、どちらにも無い登録を消させる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"`platformOnlySkills` の `a` は両環境に存在します（移植済みなので登録を削除してください）",
				"`platformOnlySkills` の `b` はどちらの環境にも存在しません（登録を削除してください）",
			}, messages(checkAllowlist([]string{"a"}, []string{"a"}, []declaredSkill{{"a", "理由"}, {"b", "理由"}})))
		})

		t.Run("理由が無く、両方の環境にある登録は、2 件とも指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, checkAllowlist([]string{"a"}, []string{"a"}, []declaredSkill{{"a", ""}}), 2)
		})
	})
}

func Test_isDeclared(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言した名前を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isDeclared([]declaredSkill{{"a", ""}}, "a"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無い名前を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isDeclared([]declaredSkill{{"a", ""}}, "b"))
		})
	})
}

func Test_onlyIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片側だけの名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a"}, onlyIn([]string{"a", "b"}, []string{"b", "c"}))
		})
	})
}

func Test_isClaudeAgent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("md の定義を対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isClaudeAgent("reviewer.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("md でないものを対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isClaudeAgent("reviewer.toml"))
		})

		// doc-pair:begin
		t.Run("訳を定義として数えない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isClaudeAgent("reviewer.ja.md"))
		})
		// doc-pair:end
	})
}

func Test_isCodexAgent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("toml の定義を対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isCodexAgent("reviewer.toml"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("md を対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isCodexAgent("reviewer.md"))
		})
	})
}

func Test_agentName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境ごとの拡張子を落として、同じ名前にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a.b", agentName("a.b.md"))
			assert.Equal(t, "a.b", agentName("a.b.toml"))
		})
	})
}

func Test_declaredSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての宣言が理由を持つ", func(t *testing.T) {
			t.Parallel()

			for _, skill := range slices.Concat(platformOnlySkills, externalSkills) {
				assert.NotEmpty(t, trimSpace(skill.reason), skill.name)
			}
		})

		t.Run("指摘が示す直す場所が、実在する", func(t *testing.T) {
			t.Parallel()

			assert.FileExists(t, "../../../"+allowlistFile)
		})
	})
}

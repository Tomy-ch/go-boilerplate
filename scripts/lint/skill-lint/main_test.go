package main

import (
	"bytes"
	"io"
	"io/fs"
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

func Test_findingsError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件数・指摘・調べた範囲を並べる", func(t *testing.T) {
			t.Parallel()

			err := findingsError{findings: []finding{{"a.md", 1, "x", "壊れている"}}}
			assert.Equal(t, "✘ skill-lint: 1 件の違反\n\n  a.md\n    :1  [x] 壊れている\n\n"+
				"検査 .claude 0 スキル / 0 エージェント / 0 Markdown、.codex 0 スキル / 0 エージェント / 0 Markdown 中 1 件 NG", err.Error())
		})
	})
}

func Test_inspection_summary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方の環境の数を並べる", func(t *testing.T) {
			t.Parallel()

			result := inspection{claude: environment{skills: []string{"a"}}, codex: environment{agents: []string{"b"}}}
			assert.Equal(t, ".claude 1 スキル / 0 エージェント / 0 Markdown、.codex 0 スキル / 1 エージェント / 0 Markdown", result.summary())
		})
	})
}

func Test_environment_summary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の名前に数を添える", func(t *testing.T) {
			t.Parallel()

			env := environment{skills: []string{"a"}, agents: []string{"a", "b"}, markdown: []string{"a", "b", "c"}}
			assert.Equal(t, "x 1 スキル / 2 エージェント / 3 Markdown", env.summary("x"))
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指摘が無ければ、調べた数を書いて成功する", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer
			require.NoError(t, run(soundFiles(), &stdout))
			assert.Contains(t, stdout.String(), "✓ skill-lint: .claude 4 スキル / 1 エージェント / ")
			assert.Contains(t, stdout.String(), "すべて OK\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指摘があれば、成功を書かずにそれを返す", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			delete(files, ".codex/agents/reviewer.toml")
			var (
				stdout   bytes.Buffer
				findings findingsError
			)
			require.ErrorAs(t, run(files, &stdout), &findings)
			require.Len(t, findings.findings, 1)
			assert.Equal(t, ".claude/agents/reviewer.md", findings.findings[0].file)
			assert.Equal(t, "cross-env", findings.findings[0].rule)
			assert.Empty(t, stdout.String())
		})

		t.Run("置き場がシンボリックリンクでも、その先の文書を調べる", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			for name, file := range maps.Clone(files) {
				if rest, ok := strings.CutPrefix(name, codexDir+"/"); ok {
					delete(files, name)
					files["shared/"+rest] = file
				}
			}
			files[codexDir] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("shared")}
			files["shared/extra.md"] = &fstest.MapFile{Data: []byte("`make ghost`")}
			var findings findingsError
			require.ErrorAs(t, run(files, io.Discard), &findings)
			require.Len(t, findings.findings, 1)
			assert.Equal(t, ".codex/extra.md", findings.findings[0].file)
		})

		t.Run("定義の置き場が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(fstest.MapFS{"makefile": {}}, io.Discard), errNoClaudeDir)
		})

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(brokenFS{MapFS: soundFiles(), broken: "."}, io.Discard), fs.ErrPermission)
		})

		t.Run("定義を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(brokenFS{MapFS: soundFiles(), broken: ".claude/agents/reviewer.md"}, io.Discard), fs.ErrPermission)
		})

		t.Run("結果を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(soundFiles(), failingWriter{}), errWrite)
		})
	})
}

func Test_inspect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形の整った定義に指摘を出さない", func(t *testing.T) {
			t.Parallel()

			result, err := inspect(soundRepository(t))
			require.NoError(t, err)
			assert.Empty(t, result.findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境どうしの対応・定義の形・参照のすべてから指摘を集める", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".claude/skills/only/x.txt"] = &fstest.MapFile{}
			delete(files, ".codex/skills/demo/agents/openai.yaml")
			files[".claude/agents/reviewer.md"] = &fstest.MapFile{Data: []byte("`make ghost`")}
			files[".codex/extra.md"] = &fstest.MapFile{Data: []byte("`docs/none.md`")}
			result, err := inspect(openFiles(t, files))
			require.NoError(t, err)
			rules := make([]string, 0, len(result.findings))
			for _, f := range result.findings {
				rules = append(rules, f.rule)
			}
			assert.Equal(t, []string{"structure", "frontmatter", "structure", "cross-env", "make-ref", "path-ref"}, rules)
		})

		t.Run("片側だけに置く宣言が古びていれば指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			for name := range files {
				if strings.HasPrefix(name, ".claude/skills/cluster-worker/") {
					delete(files, name)
				}
			}
			result, err := inspect(openFiles(t, files))
			require.NoError(t, err)
			require.Len(t, result.findings, 1)
			assert.Equal(t, allowlistFile, result.findings[0].file)
		})

		t.Run("片側だけが禁止する make ターゲットを指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".codex/rules/other.rules"] = &fstest.MapFile{Data: []byte(`prefix_rule(pattern = ["make", "lint"], decision = "forbidden")`)}
			result, err := inspect(openFiles(t, files))
			require.NoError(t, err)
			require.Len(t, result.findings, 1)
			assert.Equal(t, claudeSettings, result.findings[0].file)
		})

		t.Run("両方の環境で、静かに走らせる名前も実物の索引で解き、無いものだけを指摘する", func(t *testing.T) {
			t.Parallel()

			content := "`make ai-lint` `make ai-new-<name>`\n`make ai-absent`\n`docs/none.md`\n`make ghost` " + ignoreDirective
			files := soundFiles()
			files["makefile"] = &fstest.MapFile{Data: []byte("lint:\nnew-%:\nai-%:\n")}
			files[".claude/a.md"] = &fstest.MapFile{Data: []byte(content)}
			files[".codex/a.md"] = &fstest.MapFile{Data: []byte(content)}
			result, err := inspect(openFiles(t, files))
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{".claude/a.md", 2, "make-ref", "存在しない make ターゲットを参照しています: `make ai-absent`"},
				{".claude/a.md", 3, "path-ref", "存在しないパスを参照しています: `docs/none.md`"},
				{".codex/a.md", 2, "make-ref", "存在しない make ターゲットを参照しています: `make ai-absent`"},
				{".codex/a.md", 3, "path-ref", "存在しないパスを参照しています: `docs/none.md`"},
			}, result.findings)
		})

		t.Run("Codex の入口と同じ名前のディレクトリを、止まらずに指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			delete(files, ".codex/skills/demo/SKILL.md")
			files[".codex/skills/demo/SKILL.md/a.txt"] = &fstest.MapFile{}
			result, err := inspect(openFiles(t, files))
			require.NoError(t, err)
			assert.Equal(t, []finding{{".codex/skills/demo", 1, "structure", "`SKILL.md` がありません"}}, result.findings)
		})

		t.Run("Codex の定義を確かめられなければ、無いとせずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspect(deniedRepository(t, ".codex/skills/demo/SKILL.md"))
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = inspect(deniedRepository(t, ".codex/skills/demo/agents/openai.yaml"))
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = inspect(deniedRepository(t, ".codex/agents/reviewer.toml"))
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("どちらかの環境を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspect(brokenRepository(t, claudeSkills))
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = inspect(brokenRepository(t, codexSkills))
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("検査の途中で読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspect(brokenRepository(t, ".claude/agents/reviewer.md"))
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_repository_environment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外から持ち込むスキルを除き、エージェントは拡張子を落として返す", func(t *testing.T) {
			t.Parallel()

			codex, err := soundRepository(t).environment(codexDir, isCodexAgent)
			require.NoError(t, err)
			assert.Equal(t, []string{"demo"}, codex.skills)
			assert.Equal(t, []string{"reviewer"}, codex.agents)
			assert.Contains(t, codex.markdown, ".codex/skills/demo/SKILL.md")
			claude, err := soundRepository(t).environment(claudeDir, isClaudeAgent)
			require.NoError(t, err)
			assert.NotContains(t, claude.skills, "graphify")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキル・エージェント・文書の置き場を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := brokenRepository(t, claudeSkills).environment(claudeDir, isClaudeAgent)
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = brokenRepository(t, claudeAgents).environment(claudeDir, isClaudeAgent)
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = brokenRepository(t, claudeDir).environment(claudeDir, isClaudeAgent)
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_inspectClaudeSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形の整ったスキルに指摘を出さない", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectClaudeSkills(soundRepository(t), environment{skills: []string{"demo"}})
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入口の無いスキルを指摘し、残りも調べる", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".claude/skills/demo/SKILL.md"] = skillEntry("other")
			findings, err := inspectClaudeSkills(openFiles(t, files), environment{skills: []string{"none", "demo"}})
			require.NoError(t, err)
			assert.Equal(t, []string{
				"`SKILL.md` がありません",
				"frontmatter の `name: other` が配置名 `demo` と一致しません",
			}, messages(findings))
		})

		t.Run("入口を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspectClaudeSkills(brokenRepository(t, ".claude/skills/demo/SKILL.md"), environment{skills: []string{"demo"}})
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		// doc-pair:begin
		t.Run("訳の無いスキルを指摘し、読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			delete(files, ".claude/skills/demo/SKILL.ja.md")
			findings, err := inspectClaudeSkills(openFiles(t, files), environment{skills: []string{"demo"}})
			require.NoError(t, err)
			assert.Equal(t, []string{"対訳 `SKILL.ja.md` がありません"}, messages(findings))
			_, err = inspectClaudeSkills(brokenRepository(t, ".claude/skills/demo/SKILL.ja.md"), environment{skills: []string{"demo"}})
			require.ErrorIs(t, err, fs.ErrPermission)
		})
		// doc-pair:end
	})
}

func Test_inspectClaudeAgents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形の整ったエージェントに指摘を出さない", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectClaudeAgents(soundRepository(t), environment{agents: []string{"reviewer"}})
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の食い違いを指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".claude/agents/reviewer.md"] = skillEntry("other")
			findings, err := inspectClaudeAgents(openFiles(t, files), environment{agents: []string{"reviewer"}})
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, ".claude/agents/reviewer.md", findings[0].file)
		})

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspectClaudeAgents(soundRepository(t), environment{agents: []string{"none"}})
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_inspectClaudeMarkdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文の参照を調べる", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".claude/a.md"] = &fstest.MapFile{Data: []byte("`make ghost`")}
			findings, err := inspectClaudeMarkdown(openFiles(t, files), environment{markdown: []string{".claude/a.md"}})
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{".claude/a.md", 1, "make-ref", "存在しない make ターゲットを参照しています: `make ghost`"},
			}, findings)
		})

		t.Run("節の番号は、Claude のスキルから読む", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".claude/skills/demo/SKILL.md"] = &fstest.MapFile{Data: []byte("## 1. A\n")}
			files[".claude/a.md"] = &fstest.MapFile{Data: []byte("`demo` §1 `demo` §2")}
			env := environment{skills: []string{"demo"}, markdown: []string{".claude/a.md"}}
			findings, err := inspectClaudeMarkdown(openFiles(t, files), env)
			require.NoError(t, err)
			assert.Equal(t, []string{"`demo` に存在しない節を参照しています: §2（実在するのは §1）"}, messages(findings))
		})

		// doc-pair:begin
		t.Run("訳の参照も調べる", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".claude/a.ja.md"] = &fstest.MapFile{Data: []byte("`make ghost`")}
			findings, err := inspectClaudeMarkdown(openFiles(t, files), environment{markdown: []string{".claude/a.ja.md"}})
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{".claude/a.ja.md", 1, "make-ref", "存在しない make ターゲットを参照しています: `make ghost`"},
			}, findings)
		})
		// doc-pair:end
	})
}

func Test_inspectCodexMarkdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本の参照を調べる", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".codex/a.md"] = &fstest.MapFile{Data: []byte("`make ghost`")}
			findings, err := inspectCodexMarkdown(openFiles(t, files), environment{markdown: []string{".codex/a.md"}})
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{".codex/a.md", 1, "make-ref", "存在しない make ターゲットを参照しています: `make ghost`"},
			}, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// doc-pair:begin
		t.Run("訳は、節の参照だけを調べる", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".codex/skills/demo/SKILL.md"] = &fstest.MapFile{Data: []byte("## 1. A\n")}
			files[".codex/a.ja.md"] = &fstest.MapFile{Data: []byte("`make ghost` `demo` §2")}
			findings, err := inspectCodexMarkdown(openFiles(t, files), environment{skills: []string{"demo"}, markdown: []string{".codex/a.ja.md"}})
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, "section-ref", findings[0].rule)
		})
		// doc-pair:end
	})
}

func Test_isCodexReferenceSource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正本を対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isCodexReferenceSource(".codex/a.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// doc-pair:begin
		t.Run("訳を対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isCodexReferenceSource(".codex/a.ja.md"))
		})
		// doc-pair:end
	})
}

func Test_inspectMarkdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("節の番号は、渡した環境のスキルから読む", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".codex/skills/demo/SKILL.md"] = &fstest.MapFile{Data: []byte("## 1. A\n`demo` §1 `demo` §2\n")}
			env := environment{skills: []string{"demo"}, markdown: []string{".codex/skills/demo/SKILL.md"}}
			findings, err := inspectMarkdown(openFiles(t, files), env, codexSkills, func(string) bool { return false })
			require.NoError(t, err)
			assert.Equal(t, []string{"`demo` に存在しない節を参照しています: §2（実在するのは §1）"}, messages(findings))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキルか文書を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			all := func(string) bool { return true }
			_, err := inspectMarkdown(brokenRepository(t, ".codex/skills/demo/SKILL.md"), environment{skills: []string{"demo"}}, codexSkills, all)
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = inspectMarkdown(soundRepository(t), environment{markdown: []string{"none.md"}}, codexSkills, all)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_repository_sections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキルごとに節の番号を集める", func(t *testing.T) {
			t.Parallel()

			files := fstest.MapFS{"s/a/SKILL.md": {Data: []byte("## 1. A\n")}}
			index, err := openFiles(t, files).sections("s", []string{"a"})
			require.NoError(t, err)
			assert.Equal(t, sectionIndex{"a": {1: true}}, index)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入口の無いスキルを索引に入れない", func(t *testing.T) {
			t.Parallel()

			index, err := soundRepository(t).sections(codexSkills, []string{"none"})
			require.NoError(t, err)
			assert.Empty(t, index)
		})

		t.Run("有るかを確かめられなければ、索引から黙って外さずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := deniedRepository(t, ".claude/skills/demo/SKILL.md").sections(claudeSkills, []string{"demo"})
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := brokenRepository(t, ".codex/skills/demo/SKILL.md").sections(codexSkills, []string{"demo"})
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_inspectCodexSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須のファイルがそろえば指摘を出さない", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectCodexSkills(soundRepository(t), environment{skills: []string{"demo"}})
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メタデータと同じ名前のディレクトリを、メタデータとみなさない", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			delete(files, ".codex/skills/demo/agents/openai.yaml")
			files[".codex/skills/demo/agents/openai.yaml/a.txt"] = &fstest.MapFile{}
			findings, err := inspectCodexSkills(openFiles(t, files), environment{skills: []string{"demo"}})
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{".codex/skills/demo", 1, "structure", "`agents/openai.yaml`（Codex UI メタデータ）がありません"},
			}, findings)
		})

		t.Run("入口の無いスキルは、ファイルの欠けだけを指摘する", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectCodexSkills(soundRepository(t), environment{skills: []string{"none"}})
			require.NoError(t, err)
			assert.Equal(t, checkCodexSkillFiles(".codex/skills/none", false, false), findings)
		})

		// doc-pair:begin
		t.Run("訳の構造の崩れは、入口があるときだけ指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".codex/skills/demo/SKILL.ja.md"] = &fstest.MapFile{Data: []byte("> `SKILL.md` の翻訳\n\n## 節\n")}
			env := environment{skills: []string{"demo"}}
			findings, err := inspectCodexSkills(openFiles(t, files), env)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, ".codex/skills/demo/SKILL.ja.md", findings[0].file)
			assert.Equal(t, 3, findings[0].line)
			assert.Contains(t, findings[0].message, "見出し構造が canonical とずれています")
			delete(files, ".codex/skills/demo/SKILL.md")
			findings, err = inspectCodexSkills(openFiles(t, files), env)
			require.NoError(t, err)
			assert.Equal(t, []string{"`SKILL.md` がありません"}, messages(findings))
		})
		// doc-pair:end

		// doc-pair:begin
		t.Run("訳の無いスキルを指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			delete(files, ".codex/skills/demo/SKILL.ja.md")
			findings, err := inspectCodexSkills(openFiles(t, files), environment{skills: []string{"demo"}})
			require.NoError(t, err)
			assert.Equal(t, []string{"対訳 `SKILL.ja.md` がありません"}, messages(findings))
		})
		// doc-pair:end

		// doc-pair:begin
		t.Run("入口か訳を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := inspectCodexSkills(brokenRepository(t, ".codex/skills/demo/SKILL.md"), environment{skills: []string{"demo"}})
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = inspectCodexSkills(brokenRepository(t, ".codex/skills/demo/SKILL.ja.md"), environment{skills: []string{"demo"}})
			require.ErrorIs(t, err, fs.ErrPermission)
		})
		// doc-pair:end
	})
}

func Test_inspectCodexAgents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルと、ファイルを指すリンクの定義を通す", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files[".codex/agents/linked.toml"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("reviewer.toml")}
			findings, err := inspectCodexAgents(openFiles(t, files), environment{agents: []string{"linked", "reviewer"}})
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定義と同じ名前のディレクトリを、検査の全体で指摘する", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			delete(files, ".codex/agents/reviewer.toml")
			files[".codex/agents/reviewer.toml/a.txt"] = &fstest.MapFile{}
			result, err := inspect(openFiles(t, files))
			require.NoError(t, err)
			assert.Equal(t, []finding{
				{".codex/agents/reviewer.toml", 1, "structure", "`reviewer.toml` がファイルではありません"},
			}, result.findings)
		})
	})
}

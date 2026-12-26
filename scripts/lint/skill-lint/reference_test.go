package main

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sections() sectionIndex {
	return sectionIndex{"repo-ops": {0: true, 19: true, 99: true}, "how-to": {}}
}

func Test_checkReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在する参照を通す", func(t *testing.T) {
			t.Parallel()

			content := "`make lint` `docs/rules.md` `mise.toml` `name`"
			assert.Empty(t, checkReferences("a/SKILL.md", content, soundRepository(t)))
		})

		t.Run("参照を書いた文書の場所からも解く", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, fstest.MapFS{".claude/skills/a/scripts/run.sh": {}, "scripts/x.sh": {}})
			assert.Empty(t, checkReferences(".claude/skills/a/SKILL.md", "`scripts/run.sh`", repo))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの外を指す参照は、その先にファイルがあっても指摘する", func(t *testing.T) {
			t.Parallel()

			outside := t.TempDir()
			root := filepath.Join(outside, "repo")
			require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(outside, "shared.md"), nil, 0o600))
			assert.Equal(t, []finding{
				{"docs/a.md", 1, "path-ref", "存在しないパスを参照しています: `docs/../../shared.md`"},
			}, checkReferences("docs/a.md", "`docs/../../shared.md`", openFiles(t, os.DirFS(root))))
		})

		t.Run("無いターゲットと無いパスを、行番号を添えて指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{
				{"a/SKILL.md", 3, "make-ref", "存在しない make ターゲットを参照しています: `make ghost`"},
				{"a/SKILL.md", 4, "path-ref", "存在しないパスを参照しています: `docs/absent.md`"},
			}, checkReferences("a/SKILL.md", "見出し\n\n`make ghost`\n`docs/absent.md`", soundRepository(t)))
		})
	})
}

func Test_checkedLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フェンスの外の行を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []sourceLine{{"外", 4}}, checkedLines("```\n中\n```\n外"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外の印のある行を返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkedLines("`docs/absent.md` "+ignoreDirective))
		})
	})
}

func Test_missingPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在するパス・設定ファイルと、どちらでもない語を通す", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.Empty(t, missingPath("docs/rules.md", ".", repo))
			assert.Empty(t, missingPath("mise.toml", ".", repo))
			assert.Empty(t, missingPath("name", ".", repo))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いパスを、設定ファイルとしては二重に指摘しない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "存在しないパスを参照しています: `docs/a.yaml`", missingPath("docs/a.yaml", ".", soundRepository(t)))
		})

		t.Run("どの拡張子の設定ファイルも、点で始まる名前も指摘する", func(t *testing.T) {
			t.Parallel()

			assert.NotEmpty(t, missingPath("a.yml", ".", soundRepository(t)))
			assert.NotEmpty(t, missingPath("a.json", ".", soundRepository(t)))
			assert.NotEmpty(t, missingPath("a.toml", ".", soundRepository(t)))
			assert.NotEmpty(t, missingPath(".a.yaml", ".", soundRepository(t)))
		})

		t.Run("無い設定ファイルを指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "リポジトリに存在しない設定ファイルを参照しています: `absent.yaml`", missingPath("absent.yaml", ".", soundRepository(t)))
		})
	})
}

func Test_checkSectionReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在する節を通す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkSectionReferences("a.md", "`repo-ops` §19 と `repo-ops` section 0", sections()))
		})

		t.Run("索引に無い名前と、節の番号を持たないスキルを判定しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkSectionReferences("a.md", "`unknown` §42 と `how-to` §3", sections()))
		})

		t.Run("フェンスの中と、除外の印のある行を読まない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkSectionReferences("a.md", "```\n`repo-ops` §77\n```\n`repo-ops` §77 "+ignoreDirective, sections()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い節を、実在する節の一覧を添えて、参照ごとに指摘する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []finding{
				{"a.md", 2, "section-ref", "`repo-ops` に存在しない節を参照しています: §77（実在するのは §0 / §19 / §99）"},
				{"a.md", 2, "section-ref", "`repo-ops` に存在しない節を参照しています: §88（実在するのは §0 / §19 / §99）"},
			}, checkSectionReferences("a.md", "\n`repo-ops` §77 と `repo-ops` の §88", sections()))
		})
	})
}

func Test_describeSections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の小さい順に並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "§2 / §10", describeSections(map[float64]bool{10: true, 2: true}))
		})
	})
}

package main

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/markers"
)

const (
	toolFile     = "scripts/setup/remove-doc-language/main.go"
	toolWorkflow = ".github/workflows/doc-language-removal-check.yaml"
	propertyFile = "sonar-project.properties"
	ignoreFile   = ".gitignore"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // テストが組み立てた引数
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })

	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))

	return strings.TrimSpace(string(output))
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // テストが作った一時フォルダの中
	require.NoError(t, err)

	return string(content)
}

// toolContents は、このツールの説明の宣言がすべて当たる本文を返す。宣言を落とすと、どのファイルにも kept の行だけが残る。
func toolContents() contents {
	source := contents{}
	for _, declared := range toolReplacements() {
		source[declared.file] += declared.from
	}

	for file := range source {
		source[file] += "kept\n"
	}

	return source
}

// newRepository は、このツールと、印を持つ文書の対と、基準値を持つリポジトリを作る。
func newRepository(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, toolFile, "package main // "+toolMarker+":line\n")
	write(t, root, toolWorkflow, "name: check\n")

	for file, content := range toolContents() {
		write(t, root, file, content)
	}

	write(t, root, "a.md", "# A\n"+pairBegin+"対訳の話\n"+pairEnd+toolBegin+"道具の話\n"+toolEnd)
	write(t, root, "a.ja.md", "# あ\n")
	write(
		t,
		root,
		".github/egress.toml",
		"[job.\"doc-language-removal-check.yaml:run\"]\nallow = [\"a\"]\n\n[job.\"kept.yaml:run\"]\nallow = [\"k\"]\n",
	)
	write(t, root, checksFile, `{"checks": [{"workflow": "doc-language-removal-check.yaml"}, {"workflow": "kept.yaml"}]}`)
	write(t, root, markerbaseline.File, `{"a.md": 4}`)

	git(t, root, "init", "--quiet", "--initial-branch=main")
	git(t, root, "config", "user.name", "test")
	git(t, root, "config", "user.email", "test@example.com")
	git(t, root, "config", "commit.gpgsign", "false")
	git(t, root, "config", "core.hooksPath", filepath.Join(root, ".git", "hooks"))
	git(t, root, "add", "-A")
	git(t, root, "commit", "--quiet", "-m", "Chore: 初期化")

	return root
}

// newDeclaredRepository は、newRepository に、docReplacements の宣言がすべて当たる本文と、畳むと消えるファイルを足す。
func newDeclaredRepository(t *testing.T) string {
	t.Helper()

	root := newRepository(t)

	for file, content := range declaredContents() {
		if file == checksFile {
			content = `{"paths": [` + content + `"kept"], "checks": [{"workflow": "kept.yaml"}]}`
		}

		write(t, root, file, content)
	}

	write(t, root, removedPaths()[0]+"/SKILL.md", "kept\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "--quiet", "-m", "Chore: 宣言の本文")

	return root
}

func newFolder(root string, dryRun bool) (folder, *bytes.Buffer) {
	var output bytes.Buffer

	return folder{root: root, dryRun: dryRun, out: log.New(&output, "", 0)}, &output
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下のフォルダから動かしても、リポジトリの直下を対象にする", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)

			var stdout, stderr bytes.Buffer

			require.NoError(t, run(t.Context(), filepath.Join(root, "scripts"), []string{"--lang", "both", "--dry-run"}, &stdout, &stderr))
			assert.Equal(t, "▶ 3 件のファイルから言語選択のマーカーを解決しました（both）\n"+
				"  - 削除 / 改名 / 書き換え: 3 パス\n"+
				"  → コミット予定: "+commitSubject(both)+"\n"+
				"\nドライラン: 書き込みもコミットもしていません。\n", stdout.String())
			assert.Empty(t, stderr.String())
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("dry-run を付けなければ、撤去してコミットする", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)

			var stdout, stderr bytes.Buffer

			require.NoError(t, run(t.Context(), root, []string{"--lang", "both"}, &stdout, &stderr))
			assert.Equal(t, commitSubject(both), git(t, root, "log", "-1", "--format=%s"))
			assert.NoFileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))
		})

		t.Run("en と ja で、残す言語を選ぶ", func(t *testing.T) {
			t.Parallel()

			root := newDeclaredRepository(t)

			var stdout, stderr bytes.Buffer

			require.NoError(t, run(t.Context(), root, []string{"--lang", "en", "--dry-run"}, &stdout, &stderr))
			assert.Contains(t, stdout.String(), "  - 撤去: "+removedPaths()[0]+"\n  → コミット予定: "+commitSubject(english)+"\n")

			stdout.Reset()

			require.NoError(t, run(t.Context(), root, []string{"--lang", "ja", "--dry-run"}, &stdout, &stderr))
			assert.Contains(t, stdout.String(), "  - 撤去: "+removedPaths()[0]+"\n  → コミット予定: "+commitSubject(japanese)+"\n")
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("使い方を求められたら、何もせずに終わる", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.NoError(t, run(t.Context(), t.TempDir(), []string{"--help"}, &stdout, &stderr))
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "-lang")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語の指定が無いか、知らない値なら失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.ErrorIs(t, run(t.Context(), t.TempDir(), nil, &stdout, &stderr), errLanguage)
			require.ErrorIs(t, run(t.Context(), t.TempDir(), []string{"--lang", "fr"}, &stdout, &stderr), errLanguage)
		})

		t.Run("余分な引数が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.ErrorIs(t, run(t.Context(), t.TempDir(), []string{"--lang", "en", "ja"}, &stdout, &stderr), cliargs.ErrCount)
		})

		t.Run("リポジトリの外では失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			require.ErrorContains(t, run(t.Context(), t.TempDir(), []string{"--lang", "en", "--dry-run"}, &stdout, &stderr), "リポジトリの根が見つかりません")
		})
	})
}

func Test_folder_fold(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方を残すと、印とこのツールを落とし、基準値を数え直して、1 つのコミットにする", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, output := newFolder(root, false)

			require.NoError(t, target.fold(t.Context(), both))

			assert.Equal(t, "# A\n対訳の話\n", read(t, root, "a.md"))
			assert.Equal(t, "# あ\n", read(t, root, "a.ja.md"))
			assert.Equal(t, "kept\n", read(t, root, propertyFile))
			assert.Equal(t, "kept\n", read(t, root, ignoreFile))
			assert.Equal(t, "{}\n", read(t, root, markerbaseline.File))
			assert.Equal(t, "[job.\"kept.yaml:run\"]\nallow = [\"k\"]\n", read(t, root, ".github/egress.toml"))
			assert.NotContains(t, read(t, root, checksFile), "doc-language-removal-check.yaml")
			assert.NoFileExists(t, filepath.Join(root, filepath.FromSlash(toolFile)))
			assert.NoFileExists(t, filepath.Join(root, filepath.FromSlash(toolWorkflow)))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
			assert.Equal(t, commitSubject(both)+"\nChore: 初期化", git(t, root, "log", "--format=%s"))
			assert.True(t, strings.HasSuffix(output.String(),
				"  → コミットしました: "+commitSubject(both)+"\n\n撤去完了。戻すにはこのコミットを git revert してください。\n"))
		})

		t.Run("英語を選ぶと、対訳と、役目の無くなるファイルを消して、1 つのコミットにする", func(t *testing.T) {
			t.Parallel()

			root := newDeclaredRepository(t)
			target, _ := newFolder(root, false)

			require.NoError(t, target.fold(t.Context(), english))

			assert.Equal(t, "# A\n", read(t, root, "a.md"))
			assert.NoFileExists(t, filepath.Join(root, "a.ja.md"))
			assert.NoDirExists(t, filepath.Join(root, filepath.FromSlash(removedPaths()[0])))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
			assert.Equal(t, commitSubject(english), git(t, root, "log", "-1", "--format=%s"))
		})

		t.Run("日本語を選ぶと、対訳を正本の名前に変えて、1 つのコミットにする", func(t *testing.T) {
			t.Parallel()

			root := newDeclaredRepository(t)
			target, _ := newFolder(root, false)

			require.NoError(t, target.fold(t.Context(), japanese))

			assert.Equal(t, "# あ\n", read(t, root, "a.md"))
			assert.NoFileExists(t, filepath.Join(root, "a.ja.md"))
			assert.NoDirExists(t, filepath.Join(root, filepath.FromSlash(removedPaths()[0])))
			assert.Empty(t, git(t, root, "status", "--porcelain"))
			assert.Equal(t, commitSubject(japanese), git(t, root, "log", "-1", "--format=%s"))
		})

		t.Run("dry-run は、未コミットの変更が在っても動く", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, "new.txt", "")

			target, _ := newFolder(root, true)

			require.NoError(t, target.fold(t.Context(), both))
			assert.Equal(t, "?? new.txt", git(t, root, "status", "--porcelain"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未コミットの変更が在れば、始めない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, "new.txt", "")

			target, output := newFolder(root, false)

			var dirty *gitcommit.DirtyError

			require.ErrorAs(t, target.fold(t.Context(), both), &dirty)
			assert.Empty(t, output.String())
			assert.Equal(t, "?? new.txt", git(t, root, "status", "--porcelain"))
		})

		t.Run("基準値が壊れていれば、書き換える前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, markerbaseline.File, "[]")
			git(t, root, "commit", "--quiet", "-am", "Chore: 壊す")

			target, _ := newFolder(root, false)

			require.ErrorIs(t, target.fold(t.Context(), both), markerbaseline.ErrShape)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("宣言が本文に当たらなければ、書き換える前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			target, _ := newFolder(root, false)

			require.ErrorIs(t, target.fold(t.Context(), english), errStaleReplacement)
			assert.Empty(t, git(t, root, "status", "--porcelain"))
		})

		t.Run("リポジトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newFolder(t.TempDir(), true)

			require.ErrorContains(t, target.fold(t.Context(), both), "git ls-files に失敗しました")
		})
	})
}

func Test_folder_hasBaseline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基準値のファイルが在るかを返す", func(t *testing.T) {
			t.Parallel()

			target, _ := newFolder(newRepository(t), false)

			present, err := target.hasBaseline()
			require.NoError(t, err)
			assert.True(t, present)

			target.root = t.TempDir()

			present, err = target.hasBaseline()
			require.NoError(t, err)
			assert.False(t, present)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, markerbaseline.File, `{"a.md": 0}`)

			target, _ := newFolder(root, false)

			_, err := target.hasBaseline()

			require.ErrorIs(t, err, markerbaseline.ErrShape)
		})
	})
}

func Test_folder_load(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追跡している対象だけを読み、リンク、消したファイル、このツールを除く", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, "gone.md", "消す\n")
			require.NoError(t, os.Symlink("a.md", filepath.Join(root, "link.md")))
			git(t, root, "add", "-A")
			require.NoError(t, os.Remove(filepath.Join(root, "gone.md")))
			write(t, root, "untracked.md", "追跡しない\n")

			target, _ := newFolder(root, false)

			source, err := target.load(t.Context())

			require.NoError(t, err)
			assert.Equal(t, []string{".github/egress.toml", checksFile, ignoreFile, "a.ja.md", "a.md", propertyFile}, source.files())
			assert.Equal(t, "# あ\n", source["a.ja.md"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めないファイルは、飛ばさずに失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に縛られないので、失敗を作れない")
			}

			root := newRepository(t)
			require.NoError(t, os.Chmod(filepath.Join(root, "a.md"), 0))

			target, _ := newFolder(root, false)

			_, err := target.load(t.Context())

			require.ErrorContains(t, err, "a.md を読めません")
		})

		t.Run("途中がフォルダでなくなっていれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, "docs/b.md", "# B\n")
			git(t, root, "add", "-A")
			require.NoError(t, os.RemoveAll(filepath.Join(root, "docs")))
			write(t, root, "docs", "")

			target, _ := newFolder(root, false)

			_, err := target.load(t.Context())

			require.ErrorContains(t, err, "docs/b.md の有無を確かめられません")
		})
	})
}

func Test_folder_apply(t *testing.T) {
	t.Parallel()

	operations := []operation{{remove: "a.ja.md", write: "a.md", content: "# あ\n"}, {write: "b.md", content: "b\n"}, {remove: "c.md"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("順に行い、変わるパスを返す。在るファイルの権限は変えない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.md", "# A\n")
			write(t, root, "a.ja.md", "# あ\n")
			write(t, root, "c.md", "")

			target, _ := newFolder(root, false)

			touched, err := target.apply(operations)

			require.NoError(t, err)
			assert.Equal(t, []string{"a.ja.md", "a.md", "b.md", "c.md"}, touched)
			assert.Equal(t, "# あ\n", read(t, root, "a.md"))
			assert.Equal(t, "b\n", read(t, root, "b.md"))
			assert.NoFileExists(t, filepath.Join(root, "a.ja.md"))
			assert.NoFileExists(t, filepath.Join(root, "c.md"))

			info, err := os.Stat(filepath.Join(root, "a.md"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		})

		t.Run("dry-run では、同じパスを返して、何も変えない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			target, _ := newFolder(root, true)

			touched, err := target.apply(operations)

			require.NoError(t, err)
			assert.Equal(t, []string{"a.ja.md", "a.md", "b.md", "c.md"}, touched)

			entries, err := os.ReadDir(root)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消せなければ、正本を書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			target, _ := newFolder(root, false)

			_, err := target.apply(operations)

			require.ErrorContains(t, err, "a.ja.md を消せません")
			assert.NoFileExists(t, filepath.Join(root, "a.md"))
		})

		t.Run("書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, _ := newFolder(t.TempDir(), false)

			_, err := target.apply([]operation{{write: "absent/a.md"}})

			require.ErrorContains(t, err, "absent/a.md を書き込めません")
		})
	})
}

func Test_folder_summarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("畳んだときは、言語と、撤去したパスも出す", func(t *testing.T) {
			t.Parallel()

			target, output := newFolder("", false)

			target.summarize(japanese, 3, 5, []string{"x", "y"})

			assert.Equal(t, "▶ 3 件のファイルを畳みました（ja）\n  - 削除 / 改名 / 書き換え: 5 パス\n  - 撤去: x\n  - 撤去: y\n", output.String())
		})
	})
}

func Test_folder_removeItself(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基準値が無ければ、作らない", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(markerbaseline.File))))

			target, _ := newFolder(root, false)

			changed, err := target.removeItself(false)

			require.NoError(t, err)
			assert.Equal(t, []string{toolWorkflow, filepath.ToSlash(filepath.Dir(toolFile)), ".github/egress.toml", checksFile}, changed)
			assert.NoFileExists(t, filepath.Join(root, filepath.FromSlash(markerbaseline.File)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の宣言を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newRepository(t)
			write(t, root, checksFile, "{")

			target, _ := newFolder(root, false)

			_, err := target.removeItself(true)

			require.ErrorContains(t, err, checksFile+" を書き換えられません")
		})

		t.Run("数え直すファイルを読めなければ、基準値を書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に縛られないので、失敗を作れない")
			}

			root := newRepository(t)
			require.NoError(t, os.Chmod(filepath.Join(root, "a.md"), 0))

			target, _ := newFolder(root, false)

			_, err := target.removeItself(true)

			require.ErrorContains(t, err, "a.md を読めません")
			assert.JSONEq(t, `{"a.md": 4}`, read(t, root, markerbaseline.File))
		})

		t.Run("基準値を書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限に縛られないので、失敗を作れない")
			}

			root := newRepository(t)
			require.NoError(t, os.Chmod(filepath.Join(root, filepath.FromSlash(markerbaseline.File)), 0o400))

			target, _ := newFolder(root, false)

			_, err := target.removeItself(true)

			require.ErrorContains(t, err, "基準値を書き込めません")
		})
	})
}

func Test_folder_commit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変わったものが無ければ、コミットしたとは書かない", func(t *testing.T) {
			t.Parallel()

			target, output := newFolder(newRepository(t), false)

			require.NoError(t, target.commit(t.Context(), nil, "Docs: 空"))
			assert.Equal(t, "\n撤去完了。戻すにはこのコミットを git revert してください。\n", output.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コミットできなければ失敗する", func(t *testing.T) {
			t.Parallel()

			target, output := newFolder(newRepository(t), false)

			require.ErrorContains(t, target.commit(t.Context(), []string{"absent.md"}, "Docs: 失敗"), "git add に失敗しました")
			assert.Empty(t, output.String())
		})
	})
}

func Test_folder_path(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの直下からのパスを、ファイルのパスにする", func(t *testing.T) {
			t.Parallel()

			target, _ := newFolder("root", false)

			assert.Equal(t, filepath.Join("root", "a", "b.md"), target.path("a/b.md"))
		})
	})
}

func Test_plan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の両方を持つファイルは 1 回だけ挙げ、道具の印だけのファイルを後に続ける", func(t *testing.T) {
			t.Parallel()

			source := toolContents()
			source["b.md"] = toolBegin + "道具\n" + toolEnd + pairBegin + "対訳\n" + pairEnd
			source["a.md"] = toolBegin + "道具\n" + toolEnd + "a\n"

			operations, err := plan(both, source)

			require.NoError(t, err)
			assert.Equal(t, []operation{
				{write: "b.md", content: "対訳\n"},
				{write: ignoreFile, content: "kept\n"},
				{write: "a.md", content: "a\n"},
				{write: propertyFile, content: "kept\n"},
			}, operations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("このツールの説明の宣言が、本文に当たらなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := plan(both, contents{propertyFile: "kept\n", ignoreFile: "kept\n"})

			require.ErrorIs(t, err, errStaleReplacement)
			require.ErrorContains(t, err, "差し替えの宣言 3 件")
		})

		t.Run("道具の印が閉じていなければ失敗する", func(t *testing.T) {
			t.Parallel()

			source := toolContents()
			source["a.md"] = toolBegin

			_, err := plan(both, source)

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
		})

		t.Run("対訳の印が閉じていなければ失敗する", func(t *testing.T) {
			t.Parallel()

			source := toolContents()
			source["a.md"] = pairBegin

			_, err := plan(both, source)

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
		})
	})
}

// declaredContents は、docReplacements の宣言がすべて当たる本文を返す。
func declaredContents() contents {
	source := contents{}
	for _, declared := range docReplacements() {
		if !strings.Contains(source[declared.file], declared.from) {
			source[declared.file] += declared.from + "\n"
		}
	}

	return source
}

func Test_planChoice(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方を残すなら、本文の宣言を確かめない", func(t *testing.T) {
			t.Parallel()

			operations, err := planChoice(both, contents{"a.md": pairBegin + "対訳\n" + pairEnd})

			require.NoError(t, err)
			assert.Equal(t, []operation{{write: "a.md", content: "対訳\n"}}, operations)
		})

		t.Run("どちらの言語でも、落とすと宣言した行を落とし、残すと宣言した行と消えるファイルは報告しない", func(t *testing.T) {
			t.Parallel()

			source := declaredContents()
			source["declared.md"] = strings.Join(declaredLines(), "\n")
			source["allowed.md"] = strings.Join(allowedMentions(), "\n")
			source[removedPaths()[0]+"/SKILL.md"] = "Read `other.md` and `other.ja.md`.\n"

			operations, err := planChoice(english, source)

			require.NoError(t, err)
			assert.Contains(t, operations, operation{write: "declared.md"})

			operations, err = planChoice(japanese, source)

			require.NoError(t, err)
			assert.Contains(t, operations, operation{write: "declared.md"})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言が本文に当たらなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := planChoice(english, contents{"a.md": "a\n"})

			require.ErrorIs(t, err, errStaleReplacement)
		})

		t.Run("宣言の無い、直せない行が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			source := declaredContents()
			source["zz.md"] = "Read `other.ja.md` first.\n"

			_, err := planChoice(english, source)

			require.ErrorIs(t, err, errUnresolvedProse)
			require.ErrorContains(t, err, "  zz.md:1  Read `other.ja.md` first.")
		})
	})
}

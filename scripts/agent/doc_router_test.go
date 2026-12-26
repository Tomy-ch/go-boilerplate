package agent

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// routerFixture は、doc-router を置いた使い捨てのリポジトリ。
type routerFixture struct {
	root    string
	repo    string
	command string
	env     []string
}

// newRouterFixture は、src と dst にそれぞれ README を持つリポジトリを作ります。
func newRouterFixture(t *testing.T) routerFixture {
	t.Helper()

	root := physicalTempDir(t)
	f := routerFixture{
		root:    root,
		repo:    filepath.Join(root, "repo"),
		command: applyPatchCommand(t),
		env: []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
			"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
		},
	}

	router := filepath.Join(f.repo, ".agents", "doc-router")
	for _, dir := range []string{router, filepath.Join(f.repo, "src"), filepath.Join(f.repo, "dst")} {
		require.NoError(t, os.MkdirAll(dir, 0o750))
	}

	writeExecutable(t, filepath.Join(router, "doc-router.sh"), readText(t, repositoryFile(t, ".agents/doc-router/doc-router.sh")))
	writeText(t, filepath.Join(router, "routes.conf"), "src/* = docs/source.md\ndst/* = docs/destination.md\n")
	writeText(t, filepath.Join(f.repo, "src", "README.md"), "source\n")
	writeText(t, filepath.Join(f.repo, "dst", "README.md"), "destination\n")

	f.git(t, f.repo, "init", "--quiet")
	f.git(t, f.repo, "add", "--", ".agents", "src", "dst")
	f.git(t, f.repo, "commit", "--quiet", "-m", "fixture")

	return f
}

// applyPatchCommand は、Codex の設定が apply_patch の前に走らせるコマンドを返します。
func applyPatchCommand(t *testing.T) string {
	t.Helper()

	var config struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}

	require.NoError(t, json.Unmarshal([]byte(readText(t, repositoryFile(t, ".codex/hooks.json"))), &config))

	for _, entry := range config.Hooks["PreToolUse"] {
		if entry.Matcher == "apply_patch" {
			require.Len(t, entry.Hooks, 1)

			return entry.Hooks[0].Command
		}
	}

	require.Fail(t, "apply_patch のフックが .codex/hooks.json にありません")

	return ""
}

func writeText(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func (f routerFixture) git(t *testing.T, dir string, args ...string) {
	t.Helper()

	got, err := invocation{dir: dir, env: f.env, name: "git", args: args}.execute(t.Context())
	require.NoError(t, err)
	require.Zero(t, got.code, got.stderr)
}

// foreign は、router の無い、src に README を持つリポジトリを作ります。
func (f routerFixture) foreign(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(f.root, "foreign")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o750))
	writeText(t, filepath.Join(dir, "src", "README.md"), "foreign\n")
	f.git(t, dir, "init", "--quiet")

	return dir
}

// linked は、同じリポジトリの worktree を作ります。
func (f routerFixture) linked(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(f.root, "linked checkout")
	f.git(t, f.repo, "worktree", "add", "--quiet", "--detach", dir, "HEAD")

	return dir
}

// launch は、dir でフックを走らせ、成功したことを確かめて標準出力を返します。
func (f routerFixture) launch(t *testing.T, dir, input string) string {
	t.Helper()

	got, err := invocation{dir: dir, env: f.env, stdin: input, name: "/bin/sh", args: []string{"-c", f.command}}.execute(t.Context())
	require.NoError(t, err)
	require.Zero(t, got.code, got.stderr)

	return got.stdout
}

// advice は、フックが足した案内の文を返します。
func (f routerFixture) advice(t *testing.T, dir, input string) string {
	t.Helper()

	var output struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}

	require.NoError(t, json.Unmarshal([]byte(f.launch(t, dir, input)), &output))

	return output.HookSpecificOutput.AdditionalContext
}

func payload(t *testing.T, value map[string]any) string {
	t.Helper()

	encoded, err := json.Marshal(value)
	require.NoError(t, err)

	return string(encoded)
}

// patch は、cwd で records を当てる apply_patch の入力を返します。
func patch(t *testing.T, cwd string, records ...string) string {
	t.Helper()

	command := "*** Begin Patch\n" + strings.Join(records, "\n") + "\n*** End Patch"

	return payload(t, map[string]any{
		"cwd": cwd, "tool_name": "apply_patch", "tool_input": map[string]any{"command": command},
	})
}

func TestDocRouterApplyPatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("checkout ルートからの相対パスと絶対パスを案内する", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			got := f.advice(t, f.repo, patch(t, f.repo,
				"*** Add File: src/new.ts",
				"*** Delete File: "+filepath.Join(f.repo, "dst", "old.ts"),
			))

			assert.Contains(t, got, "src/new.ts: governed by src/README.md")
			assert.Contains(t, got, "dst/old.ts: governed by dst/README.md")
		})

		t.Run("サブディレクトリから移動元と移動先を解決し重複するパスを除く", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			cwd := filepath.Join(f.repo, "src")
			got := f.advice(t, cwd, patch(t, cwd,
				"*** Update File: old.ts",
				"*** Move to: ../dst/new.ts",
				"*** Update File: "+filepath.Join(f.repo, "dst", "new.ts"),
			))

			assert.Contains(t, got, "src/old.ts: governed by src/README.md")
			assert.Contains(t, got, "dst/new.ts: governed by dst/README.md")
			assert.Equal(t, 1, strings.Count(got, "dst/new.ts:"))
		})

		t.Run("リンクされた worktree を起点にする", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			cwd := filepath.Join(f.linked(t), "dst")

			assert.Contains(t, f.advice(t, cwd, patch(t, cwd, "*** Add File: new.ts")), "dst/new.ts: governed by dst/README.md")
		})

		t.Run("フックの起動場所と異なる作業ディレクトリから未作成の移動先を案内する", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			got := f.advice(t, f.repo, patch(t, filepath.Join(f.repo, "src"),
				"*** Update File: ./old name.ts",
				"*** Move to: ../dst/new folder/new name.ts",
			))

			assert.Contains(t, got, "src/old name.ts: governed by src/README.md")
			assert.Contains(t, got, "dst/new folder/new name.ts: governed by dst/README.md")
		})

		t.Run("同じ相対パスでも別 worktree のファイルを区別し、同じ物理パスの別名はまとめる", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			linked := f.linked(t)
			require.NoError(t, os.Symlink(linked, filepath.Join(f.repo, "linked-alias")))

			linkedFile := filepath.Join(linked, "src", "new.ts")
			got := f.advice(t, f.repo, patch(t, f.repo,
				"*** Add File: src/new.ts",
				"*** Add File: "+linkedFile,
				"*** Add File: linked-alias/src/new.ts",
			))

			assert.Contains(t, got, "Read before editing — src/new.ts: governed by src/README.md")
			assert.Contains(t, got, "\n"+linkedFile+": governed by src/README.md")
			assert.Equal(t, 1, strings.Count(got, linkedFile))
			assert.NotContains(t, got, "linked-alias")
		})

		t.Run("入れ子の別リポジトリは案内せず、混在する通常の対象は残す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			nested := filepath.Join(f.repo, "src", "nested")
			require.NoError(t, os.Mkdir(nested, 0o750))
			f.git(t, nested, "init", "--quiet")

			got := f.advice(t, f.repo, patch(t, f.repo, "*** Add File: src/nested/no.ts", "*** Add File: src/yes.ts"))

			assert.Contains(t, got, "src/yes.ts: governed by src/README.md")
			assert.NotContains(t, got, "nested/no.ts")
		})

		t.Run("Update に続かない移動先を案内しない", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			got := f.advice(t, f.repo, patch(t, f.repo, "*** Add File: src/yes.ts", "*** Move to: dst/no.ts"))

			assert.Contains(t, got, "src/yes.ts: governed by src/README.md")
			assert.NotContains(t, got, "dst/no.ts")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無関係な checkout で起動すると黙って通す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			foreign := f.foreign(t)

			assert.Empty(t, f.launch(t, foreign, patch(t, foreign, "*** Update File: src/file.ts")))
		})

		t.Run("作業ディレクトリが無関係な checkout なら黙って通す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Empty(t, f.launch(t, f.repo, patch(t, f.foreign(t), "*** Update File: "+filepath.Join(f.repo, "src", "file.ts"))))
		})

		t.Run("対象が無関係な checkout のファイルなら黙って通す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Empty(t, f.launch(t, f.repo, patch(t, f.repo, "*** Update File: "+filepath.Join(f.foreign(t), "src", "file.ts"))))
		})

		t.Run("壊れた入力を黙って通す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Empty(t, f.launch(t, f.repo, "{invalid"))
		})

		t.Run("入力を読み切らずに終わっても黙って通す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			foreign := f.foreign(t)

			assert.Empty(t, f.launch(t, foreign, patch(t, foreign, "*** Update File: "+strings.Repeat("a", 1<<20))))
		})

		t.Run("完結していないパッチを案内しない", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Empty(t, f.launch(t, f.repo, payload(t, map[string]any{
				"cwd": f.repo, "tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: src/unfinished.ts"},
			})))
		})

		t.Run("リモート編集をホスト側の作業ディレクトリに割り当てない", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Empty(t, f.launch(t, f.repo, payload(t, map[string]any{
				"cwd": f.repo, "tool_name": "apply_patch", "tool_target_is_remote": true,
				"tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: src/file.ts\n*** End Patch"},
			})))
		})

		t.Run("jq がなければ編集を妨げない", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)
			tools := filepath.Join(f.root, "tools")
			require.NoError(t, os.Mkdir(tools, 0o750))

			for _, tool := range []string{"git", "dirname", "sh"} {
				executable, err := exec.LookPath(tool)
				require.NoError(t, err)
				require.NoError(t, os.Symlink(executable, filepath.Join(tools, tool)))
			}

			input := patch(t, f.repo, "*** Add File: src/file.ts")
			require.NotEmpty(t, f.launch(t, f.repo, input))

			f.env = []string{"PATH=" + tools}
			assert.Empty(t, f.launch(t, f.repo, input))
		})
	})
}

func TestDocRouterFilePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Edit から受け取ったファイルを案内する", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Contains(t, f.advice(t, f.repo, payload(t, map[string]any{
				"tool_name": "Edit", "tool_input": map[string]any{"file_path": filepath.Join(f.repo, "dst", "edited.ts")},
			})), "dst/edited.ts: governed by dst/README.md")
		})

		t.Run("Write から受け取ったファイルを案内する", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Contains(t, f.advice(t, f.repo, payload(t, map[string]any{
				"tool_name": "Write", "tool_input": map[string]any{"file_path": filepath.Join(f.repo, "dst", "edited.ts")},
			})), "dst/edited.ts: governed by dst/README.md")
		})

		t.Run("該当する文書がなければ黙って通す", func(t *testing.T) {
			t.Parallel()

			f := newRouterFixture(t)

			assert.Empty(t, f.launch(t, f.repo, payload(t, map[string]any{
				"tool_input": map[string]any{"file_path": filepath.Join(f.repo, "unrouted.ts")},
			})))
		})
	})
}

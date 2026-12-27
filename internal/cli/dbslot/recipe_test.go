package dbslot

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
)

const (
	// callEnd は、呼び出しの記録の区切りです。引数は改行を含みます。
	callEnd = "\x1e"

	// goStub は、知らない呼び出しを失敗させます。
	goStub = `#!/bin/sh
log() { { printf '%s' "$1"; shift; printf '[%s]' "$@"; printf '\036'; } >> "$STATE/calls"; }
case "$1" in
test) log "go LOCAL=$DB_NAME_LOCAL TEST=$DB_NAME_TEST" "$@"; exit 0 ;;
list) echo pkg/a; exit 0 ;;
esac
log go "$@"
[ "$1" = run ] || exit 97
case "$2" in
./scripts/agent/load-band) echo "GO_TEST_LOAD_ENV=''"; exit 0 ;;
./scripts/toolchain/tool-image) echo tag; exit 0 ;;
./scripts/app/realtime-reset) exit 0 ;;
./cmd/) ;;
*) exit 97 ;;
esac
case "$3" in migrate-down | migrate-up | db-seed) exit 0 ;; db-slot) ;; *) exit 97 ;; esac
sub=$4
case "$sub" in
env) cat "$STATE/env"; exit 0 ;;
stop | heartbeat) exit 0 ;;
release) [ ! -e "$STATE/release-fails" ] || exit 1; mv "$STATE/env.released" "$STATE/env"; rm -f .gobp-db-slot; exit 0 ;;
acquire) mv "$STATE/env.acquired" "$STATE/env"; mv "$STATE/slot.acquired" .gobp-db-slot; exit 0 ;;
require-owner) ;;
*) exit 97 ;;
esac
. "$STATE/env"
shift 4
named= db= role=
while [ $# -gt 0 ]; do
	case "$1" in
	--db) named=1; db=$2; shift ;;
	--role) role=$2; shift ;;
	--allow-no-git) ;;
	*) exit 97 ;;
	esac
	shift
done
[ -n "$named" ] || { [ -n "$DB_LOCAL" ]; exit; }
if [ ! -e "$STATE/deny-named" ] && [ -n "$db" ]; then
	case "$role" in
	local) [ "$db" != "$DB_LOCAL" ] || exit 0 ;;
	test) [ "$db" != "$DB_TEST" ] || exit 0 ;;
	*) for owned in "$DB_LOCAL" "$DB_TEST" "$SCHEMA_GEN_DB"; do [ "$db" != "$owned" ] || exit 0; done ;;
	esac
fi
echo "not owned: $db" >&2
exit 1
`

	// recordStub の出力は、db-ensure の存在確認（1）と、図の有無の検査（<svg）の両方を満たします。
	recordStub = `#!/bin/sh
{ printf '%s DB=%s' "${0##*/}" "$DB"; printf '[%s]' "$@"; printf '\036'; } >> "$STATE/calls"
echo '1 <svg >'
`

	// gitStub は、親の GIT_DIR が worktree の削除へ引き継がれないことを確かめるためのものです。
	gitStub = `#!/bin/sh
{ printf 'git GIT_DIR=%s' "$GIT_DIR"; printf '[%s]' "$@"; printf '\036'; } >> "$STATE/calls"
[ "$2" != --local-env-vars ] || echo GIT_DIR
`

	notUsedDBMessage      = "は使いません"
	ignoredErrorsMessage  = "make -i では実行しません"
	noAppProjectMessage   = "app のプロジェクトを持ちません"
	noRealtimeMessage     = "Realtime の table を持ちません"
	foreignLocalMessage   = "not owned: wt3_local"
	slotThreeFile         = "SLOT=3\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n"
	wantLocalOfTestTarget = "go LOCAL=wt3_local TEST=wt3_test"
)

// recipeWorld は、レシピから見える checkout の状態です。
type recipeWorld struct {
	env          Values // いま所有しているもの
	released     Values // slot-free の後に所有しているもの
	acquired     Values // slot-acquire の後に所有しているもの
	slotFile     string // make の起動時の .gobp-db-slot（空なら無し）
	denyNamed    bool   // 引数の無い require-owner は通し、名前の確認だけを失敗させる
	releaseFails bool
	environ      []string
}

type recipeResult struct {
	output string
	calls  []string
	err    error
}

// writes は、呼び出しのうち、DB・コンテナ・worktree に触れるものとテストの実行だけを、順に返します。
func (r recipeResult) writes() []string {
	var got []string

	for _, call := range r.calls {
		switch {
		case strings.HasPrefix(call, "docker "), strings.HasPrefix(call, "go LOCAL="),
			strings.Contains(call, "realtime-reset"), strings.Contains(call, "[worktree][remove]"),
			strings.Contains(call, "[migrate-down]"), strings.Contains(call, "[migrate-up]"), strings.Contains(call, "[db-seed]"):
			got = append(got, call)
		}
	}

	return got
}

// written は、call を含む書き込みがあったかを返します。
func (r recipeResult) written(call string) bool {
	return strings.Contains(strings.Join(r.writes(), "\n"), call)
}

func mainCheckoutWorld() recipeWorld {
	return recipeWorld{env: Values{
		Git: GitMainCheckout, DBLocal: "local", DBTest: "test", SchemaGenDB: "gen_schema",
		AppProject: "gobp-app-x", RealtimeTableSuffix: "local",
	}}
}

// slotWorld は、スロット 3 を保持する worktree です。解放すると、git の構成に応じた状態へ移ります。
func slotWorld(git GitContext) recipeWorld {
	world := recipeWorld{
		env: Values{
			Git: git, SlotHeld: true, DBLocal: "wt3_local", DBTest: "wt3_test", SchemaGenDB: "gen_schema_wt3",
			AppProject: "gobp-wt-3", RealtimeTableSuffix: "local_wt3",
		},
		released: Values{Git: GitLinkedWorktree},
		slotFile: slotThreeFile,
	}
	if git == GitMainCheckout {
		world.released = mainCheckoutWorld().env
	}

	return world
}

// noSlotWorld は、スロットを保持しないリンク worktree です。取得するとスロット 5 になります。
func noSlotWorld() recipeWorld {
	return recipeWorld{
		env: Values{Git: GitLinkedWorktree},
		acquired: Values{
			Git: GitLinkedWorktree, SlotHeld: true, DBLocal: "wt5_local", DBTest: "wt5_test", SchemaGenDB: "gen_schema_wt5",
			AppProject: "gobp-wt-5", RealtimeTableSuffix: "local_wt5",
		},
	}
}

// runRecipe は、一時フォルダで本物の makefile を動かし、外部コマンドの呼び出しを記録します。
func runRecipe(t *testing.T, world recipeWorld, args ...string) recipeResult {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	makePath, err := exec.LookPath("make")
	require.NoError(t, err)

	dir, state := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(root, "makefile"), filepath.Join(dir, "makefile")))
	require.NoError(t, os.Symlink(filepath.Join(root, ".makefiles"), filepath.Join(dir, ".makefiles")))
	writeRecipeFile(t, filepath.Join(dir, "database", "maintenance", "drop-all-tables.sql"), "")
	writeRecipeFile(t, filepath.Join(state, "calls"), "")
	writeRecipeFile(t, filepath.Join(state, "env"), RenderEnv(world.env))
	writeRecipeFile(t, filepath.Join(state, "env.released"), RenderEnv(world.released))
	writeRecipeFile(t, filepath.Join(state, "env.acquired"), RenderEnv(world.acquired))
	writeRecipeFile(t, filepath.Join(state, "slot.acquired"), "SLOT=5\nDB_NAME_LOCAL=wt5_local\nDB_NAME_TEST=wt5_test\n")
	if world.slotFile != "" {
		writeSlot(t, dir, world.slotFile)
	}
	if world.denyNamed {
		writeRecipeFile(t, filepath.Join(state, "deny-named"), "")
	}
	if world.releaseFails {
		writeRecipeFile(t, filepath.Join(state, "release-fails"), "")
	}

	cmd := exec.CommandContext(t.Context(), makePath, append([]string{"--no-print-directory"}, args...)...) //nolint:gosec // 引数はテストの中の固定値だけ
	cmd.Dir = dir
	// 親の環境を継がない。親の make の MAKEFLAGS と、本物の docker へ届く PATH を持ち込まないため。
	cmd.Env = append([]string{"PATH=" + stubBin(t), "HOME=" + dir, "STATE=" + state}, world.environ...)

	output, runErr := cmd.CombinedOutput()

	logged, err := os.ReadFile(filepath.Join(state, "calls")) //nolint:gosec // テストが作った一時ファイル
	require.NoError(t, err)

	calls := strings.Split(string(logged), callEnd)

	return recipeResult{output: string(output), calls: calls[:len(calls)-1], err: runErr}
}

func writeRecipeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), dirPerm))
	require.NoError(t, os.WriteFile(path, []byte(content), filePerm))
}

// stubBin は、偽のコマンドと、レシピが使う本物の小さなコマンドだけを置いたディレクトリを返します。
func stubBin(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	for name, body := range map[string]string{"go": goStub, "docker": recordStub, "git": gitStub, "gh": "#!/bin/sh\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700)) //nolint:gosec // 起動するスタブなので実行権限が要る
	}
	for _, tool := range []string{"sh", "cat", "echo", "grep", "mkdir", "mv", "rm", "sed", "tr", "env"} {
		path, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(bin, tool)))
	}

	return bin
}

// requireStopped は、レシピが message を示して失敗し、writes に当たる呼び出しが無いことを確かめます。
func requireStopped(t *testing.T, got recipeResult, message string) {
	t.Helper()

	var exitErr *exec.ExitError

	require.ErrorAs(t, got.err, &exitErr, got.output)
	assert.Contains(t, got.output, message)
	assert.Empty(t, got.writes())
}

// denied は、名前の確認だけが失敗する主 checkout です。
func denied() recipeWorld {
	world := mainCheckoutWorld()
	world.denyNamed = true

	return world
}

func withEnviron(world recipeWorld, environ ...string) recipeWorld {
	world.environ = environ

	return world
}

func TestDatabaseRecipes_ownership(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自分の DB を渡した汎用のターゲットは、その DB だけに書き込む", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "db-reinit", "DB=wt3_test")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 3)
			assert.Contains(t, got.writes()[0], "[-d][wt3_test]")
			assert.Contains(t, got.writes()[1], "[db-migrate-ci-up][DB=wt3_test]")
			assert.Contains(t, got.writes()[2], "[db-seed-ci][DB=wt3_test]")
		})

		t.Run("DB を渡さなければ、自分の local を使う", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "db-seed")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[DB=wt3_local]"))
		})

		t.Run("CI の down は、所有を確かめてから走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-migrate-ci-down", "DB=test")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{
				"go[run][./cmd/][db-slot][require-owner][--db][test][--allow-no-git]",
				"go[run][./cmd/][migrate-down][--database][test]",
			}, got.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有しない DB の表を消さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-drop-tables"), "not owned: local")
		})

		t.Run("所有しない DB へ migration を適用しない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-migrate-up"), "not owned: local")
		})

		t.Run("所有しない DB へ段数付きの migration を適用しない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-migrate-up-2"), "not owned: local")
		})

		t.Run("所有しない DB の migration を戻さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-migrate-down"), "not owned: local")
		})

		t.Run("所有しない DB の migration を段数付きで戻さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-migrate-down-2"), "not owned: local")
		})

		t.Run("所有しない DB へシードを入れない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-seed"), "not owned: local")
		})

		t.Run("所有しない DB を作らない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-ensure"), "not owned: local")
		})

		t.Run("所有しない DB を作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-reinit"), "not owned: local")
		})

		t.Run("CI の down も、所有しない DB を戻さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-migrate-ci-down"), "not owned: local")
		})

		t.Run("CI の段数付きの down も、所有しない DB を戻さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "db-migrate-ci-down-2"), "not owned: local")
		})

		t.Run("空の DB は、省略とみなさず止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "db-drop-tables", "DB="), "not owned: ")
		})

		t.Run("ノーブレークスペースの付いた名前は、付いたまま確認へ渡して止める", func(t *testing.T) {
			t.Parallel()

			world := slotWorld(GitLinkedWorktree)
			world.slotFile = "SLOT=3\nDB_NAME_LOCAL=wt3_local\u00a0\nDB_NAME_TEST=wt3_test\n"

			got := runRecipe(t, world, "db-local-reinit")
			requireStopped(t, got, "not owned: wt3_local\u00a0")
		})

		t.Run("スロットのファイルが名前を二重に定義していれば、make の選んだ名前を確認へ渡して止める", func(t *testing.T) {
			t.Parallel()

			world := slotWorld(GitLinkedWorktree)
			world.slotFile = slotThreeFile + "DB_NAME_LOCAL := wt7_local\n"

			requireStopped(t, runRecipe(t, world, "db-local-reinit"), "not owned: wt7_local")
		})

		t.Run("確認の定義をコマンド行で置き換えても、確認は外れない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "db-local-seed", "DB_LOCAL=local", "require_owned_db=:", "require_role_db=:")
			requireStopped(t, got, "not owned: local")
		})

		t.Run("環境に残った古いスロットの名前では書き込まない", func(t *testing.T) {
			t.Parallel()

			world := withEnviron(mainCheckoutWorld(), "DB_NAME_LOCAL=wt3_local", "DB_NAME_TEST=wt3_test")

			requireStopped(t, runRecipe(t, world, "db-local-reinit"), foreignLocalMessage)
		})
	})
}

func TestDatabaseRecipes_goalsInOneMake(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("test と local の作り直しを並べると、両方が走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-test-reinit", "db-local-reinit")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[-d][test]"))
			assert.True(t, got.written("[-d][local]"))
		})

		t.Run("スロットの取得は、取得した 2 つの DB を作り直してから table を消す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, noSlotWorld(), "slot-acquire")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[-d][wt5_local]"))
			assert.True(t, got.written("[-d][wt5_test]"))
			assert.Contains(t, got.writes()[len(got.writes())-1], "realtime-reset")
		})

		t.Run("解放した主 checkout で続けてテストすると、解放の後に所有する DB を使う", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "go-test")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("go LOCAL=local TEST=test"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解放の後の作り直しは、手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "db-local-reinit"), foreignLocalMessage)
		})

		t.Run("解放の後の汎用のターゲットは、手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "db-migrate-down"), foreignLocalMessage)
		})

		t.Run("所有を確かめた後に解放しても、続く作り直しは手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitMainCheckout), "require-db-owner", "slot-free", "db-test-reinit")
			requireStopped(t, got, "not owned: wt3_test")
		})

		t.Run("取得の後に並べた作り直しは、make の起動時の名前を使わない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, noSlotWorld(), "slot-acquire", "db-local-reinit")
			require.Error(t, got.err)
			assert.Contains(t, got.output, "not owned: local")
			assert.False(t, got.written("[-d][local]"))
		})
	})
}

func TestDatabaseRecipes_aliases(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名と同じ DB を渡しても通す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(mainCheckoutWorld(), "DB=local"), "db-local-seed")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-seed-ci][DB=local]"))
		})

		t.Run("local の段数付きの up が走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-local-migrate-up-2")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-migrate-ci-up-2][DB=local]"))
		})

		t.Run("local の段数付きの down が走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-local-migrate-down-2")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-migrate-ci-down-2][DB=local]"))
		})

		t.Run("test の段数付きの up が走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-test-migrate-up-2")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-migrate-ci-up-2][DB=test]"))
		})

		t.Run("test の段数付きの down が走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-test-migrate-down-2")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-migrate-ci-down-2][DB=test]"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンド行で他人の DB を渡されたら、読み替えずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "db-local-reinit", "DB=wt3_local"), notUsedDBMessage)
		})

		t.Run("環境に他人の DB が残っていたら、読み替えずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "DB=wt3_local"), "db-test-reinit"), notUsedDBMessage)
		})

		t.Run("自分のものでも、別名と違う役割の DB なら止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "db-local-migrate-down", "DB=test"), notUsedDBMessage)
		})

		t.Run("コマンド行の空の DB で止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "db-local-seed", "DB="), notUsedDBMessage)
		})

		t.Run("環境の空の DB で止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "DB="), "db-test-migrate-up"), notUsedDBMessage)
		})

		t.Run("役割の違う DB を指すように名前を上書きしても止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "db-local-reinit", "DB_LOCAL=test"), "not owned: test")
		})

		t.Run("db-init は、自分の DB でも指定を受け付けない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "db-init", "DB=local"), "DB は指定できません")
		})

		t.Run("db-init-local は、環境に残った他人の DB で止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "DB=wt3_local"), "db-init-local"), notUsedDBMessage)
		})
	})
}

func TestSlotRecipes_ignoredErrors(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("i を含む変数の値を、-i と取り違えない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-local-seed", "DIR=ixi")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-seed-ci][DB=local]"))
		})

		t.Run("i を含むインクルード先を、-i と取り違えない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "-I", "xix", "db-local-seed")
			require.NoError(t, got.err, got.output)
		})

		t.Run("-k と -j では止めない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "-k", "-j2", "db-local-seed")
			require.NoError(t, got.err, got.output)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名と汎用のターゲットを断る", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-local-reinit"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-ki", "db-seed"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "--ignore-errors", "db-reinit"), ignoredErrorsMessage)
		})

		t.Run("フラグをどう並べても、環境から渡しても断る", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-k", "-i", "db-local-seed"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-I", "inc", "-i", "db-local-seed"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "-j2", "db-local-seed", "DIR=x"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "MAKEFLAGS=ki"), "db-local-seed"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "MAKEFLAGS=-i"), "db-local-seed"), ignoredErrorsMessage)
		})

		t.Run("初期化を断る", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-init"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-init-local"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-init-test"), ignoredErrorsMessage)
		})

		t.Run("スロットの取得・解放・撤収を断る", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, noSlotWorld(), "-i", "slot-acquire"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, slotWorld(GitLinkedWorktree), "-i", "slot-free"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, slotWorld(GitLinkedWorktree), "-i", "slot-release"), ignoredErrorsMessage)
		})

		t.Run("app の停止と CI のテストを断る", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "serve-stop"), ignoredErrorsMessage)
			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "-i", "go-test-cover-ci"), ignoredErrorsMessage)
		})
	})
}

func TestSlotRecipes_appProject(t *testing.T) {
	t.Parallel()

	const (
		stop    = "go[run][./cmd/][db-slot][stop]"
		release = "go[run][./cmd/][db-slot][release][--remove-images]"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("serve-stop は、停止を db-slot stop だけに任せる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "serve-stop")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{stop}, got.calls)
		})

		t.Run("slot-release は、解放の後に、この worktree だけを削除する", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(slotWorld(GitLinkedWorktree), "GIT_DIR=/elsewhere"), "slot-release")
			require.NoError(t, got.err, got.output)
			assert.Contains(t, got.calls, release)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "git GIT_DIR=[worktree][remove]", "別のリポジトリを指す GIT_DIR を残さない")
		})

		t.Run("スロットの無いリンク worktree も撤収でき、docker には触れない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, noSlotWorld(), "slot-release")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "[worktree][remove]")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解放に失敗したら、worktree を削除しない", func(t *testing.T) {
			t.Parallel()

			world := slotWorld(GitLinkedWorktree)
			world.releaseFails = true

			got := runRecipe(t, world, "slot-release")
			requireStopped(t, got, "")
			assert.Contains(t, got.calls, release)
		})

		t.Run("主 checkout は、解放もせずに断る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(slotWorld(GitMainCheckout), "GIT_DIR=/elsewhere"), "slot-release")
			requireStopped(t, got, "リンク worktree でだけ実行できます")
			assert.NotContains(t, got.calls, release)
		})

		t.Run("app のプロジェクトが無い worktree は、共有インフラのプロジェクトへ落ちずに止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, noSlotWorld(), "-o", "require-db-owner", "realtime-provision"), noAppProjectMessage)
		})

		t.Run("Realtime の名前が無い worktree は、インフラを起こす前に止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, noSlotWorld(), "-o", "require-db-owner", "realtime-reset"), noRealtimeMessage)
		})
	})
}

func TestGoTestRecipes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("go-test は、環境の古い名前ではなく、所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			world := withEnviron(slotWorld(GitLinkedWorktree), "DB_NAME_LOCAL=wt9_local", "DB_NAME_TEST=wt9_test")

			got := runRecipe(t, world, "go-test")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written(wantLocalOfTestTarget))
		})

		t.Run("go-test-cached も、所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "go-test-cached")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written(wantLocalOfTestTarget))
		})

		t.Run("go-test-cover-ci も、所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "go-test-cover-ci")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written(wantLocalOfTestTarget))
		})

		t.Run("許す APP_ENV は、config が local 系とみなすものと一致する", func(t *testing.T) {
			t.Parallel()

			assertAppEnvMatchesConfig(t, config.EnvLocal)
			assertAppEnvMatchesConfig(t, config.EnvCI)
			assertAppEnvMatchesConfig(t, config.EnvTest)
			assertAppEnvMatchesConfig(t, config.EnvDevelopment)
			assertAppEnvMatchesConfig(t, "stg")
			assertAppEnvMatchesConfig(t, "prd")
			assertAppEnvMatchesConfig(t, config.EnvDast)
		})

		t.Run("空の APP_ENV は、未設定と同じに通す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="), "go-test")
			require.NoError(t, got.err, got.output)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有する local が無ければ、共有の DB へ落ちずに止まる", func(t *testing.T) {
			t.Parallel()

			world := slotWorld(GitLinkedWorktree)
			world.env.DBLocal = ""

			requireStopped(t, runRecipe(t, world, "go-test-cover-ci"), "local 系のデータベースを持ちません")
		})

		t.Run("所有する test が無ければ、共有の DB へ落ちずに止まる", func(t *testing.T) {
			t.Parallel()

			world := slotWorld(GitLinkedWorktree)
			world.env.DBTest = ""

			requireStopped(t, runRecipe(t, world, "go-test-cover-ci"), "テスト用のデータベースを持ちません")
		})
	})
}

func assertAppEnvMatchesConfig(t *testing.T, appEnv string) {
	t.Helper()

	got := runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+appEnv), "go-test")
	assert.Equal(t, config.IsLocalClassEnv(appEnv), got.err == nil, appEnv+": "+got.output)
}

// TestDatabaseRecipes_declarations は、レシピを実行せずに文面を検査します。
func TestDatabaseRecipes_declarations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB を名前で操作するターゲットのうち、確認を省くのは CI の up と seed だけ", func(t *testing.T) {
			t.Parallel()

			guarded, unguarded := databaseTargets(t)
			assert.ElementsMatch(t, []string{"db-migrate-ci-up", "db-migrate-ci-up-%", "db-seed-ci"}, unguarded)
			assert.ElementsMatch(t, []string{
				"db-drop-tables", "db-reinit", "db-ensure", "db-seed",
				"db-migrate-up", "db-migrate-up-%", "db-migrate-down", "db-migrate-down-%",
				"db-migrate-ci-down", "db-migrate-ci-down-%",
			}, guarded)
		})

		t.Run("ターゲット固有の DB を定義しない", func(t *testing.T) {
			t.Parallel()

			assert.NotRegexp(t, `(?m)^[^\t#\n=]+:[ \t]*(override |export )*DB[ \t]*[:+?]*=`, databaseMakefiles(t))
		})
	})
}

func databaseMakefiles(t *testing.T) string {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join("..", "..", "..", ".makefiles", "*", "*.mk"))
	require.NoError(t, err)
	require.NotEmpty(t, paths)

	var all strings.Builder
	for _, path := range paths {
		content, err := os.ReadFile(path) //nolint:gosec // リポジトリの中の makefile だけ
		require.NoError(t, err)
		all.Write(content)
		all.WriteString("\n")
	}

	return all.String()
}

// databaseTargets は、$(DB) を操作へ渡すターゲットを、同じ行の先に確認があるものと無いものに分けて返します。
func databaseTargets(t *testing.T) ([]string, []string) {
	t.Helper()

	var guarded, unguarded []string

	header := regexp.MustCompile(`^([A-Za-z][\w%-]*):`)
	operation := regexp.MustCompile(`docker compose|tool_run|go run \./cmd/ (migrate|db-seed)|\$\(MAKE\) db-`)
	target := ""

	for line := range strings.SplitSeq(strings.ReplaceAll(databaseMakefiles(t), "\\\n", " "), "\n") {
		if match := header.FindStringSubmatch(line); match != nil {
			target = match[1]
		}
		at := operation.FindStringIndex(line)
		if !strings.HasPrefix(line, "\t") || at == nil || !strings.Contains(line, "$(DB)") {
			continue
		}
		if strings.Contains(line[:at[0]], "$(call require_owned_db,$(DB)") {
			guarded = append(guarded, target)
		} else {
			unguarded = append(unguarded, target)
		}
	}

	return guarded, unguarded
}

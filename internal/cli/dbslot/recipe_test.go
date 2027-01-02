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

	notUsedDBMessage    = "は使いません"
	noAppProjectMessage = "app のプロジェクトを持ちません"
	noRealtimeMessage   = "Realtime の table を持ちません"
	foreignLocalMessage = "not owned: wt3_local"
	slotThreeFile       = "SLOT=3\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n"
)

// recipeWorld は、レシピから見える checkout の状態です。
type recipeWorld struct {
	env      Values   // いま所有しているもの
	released Values   // slot-free の後に所有しているもの
	acquired Values   // slot-acquire の後に所有しているもの
	slotFile string   // make の起動時の .gobp-db-slot（空なら無し）
	markers  []string // 偽のコマンドの振る舞いを変える印（testdata/recipebin が読む）
	environ  []string
}

type recipeResult struct {
	dir    string // レシピを動かした checkout（リンクを解決した場所）
	output string
	calls  []string
	uses   []slotUseRecord // withSlotUse を付けたときだけ、偽の go と docker の呼び出しごとに 1 つ
	err    error
}

// writes は、呼び出しのうち、DB・コンテナ・worktree・スロットに触れるものとテストの実行だけを、順に返します。
func (r recipeResult) writes() []string {
	var got []string

	for _, call := range r.calls {
		switch {
		case strings.HasPrefix(call, "docker "), strings.HasPrefix(call, "go LOCAL="),
			strings.Contains(call, "realtime-reset"), strings.Contains(call, "[worktree][remove]"),
			strings.Contains(call, "[db-slot][acquire]"), strings.Contains(call, "[db-slot][stop]"),
			strings.Contains(call, "[db-slot][release]"), strings.Contains(call, "[db-slot][heartbeat]"),
			strings.Contains(call, "[migrate-down]"), strings.Contains(call, "[migrate-up]"), strings.Contains(call, "[db-seed]"),
			strings.Contains(call, "[fix-collation]"):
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
		released: Values{Git: GitLinkedWorktree, InfraNoRecreate: noRecreateFlag},
		slotFile: slotThreeFile,
	}
	if git == GitMainCheckout {
		world.released = mainCheckoutWorld().env
	} else {
		world.env.InfraNoRecreate = noRecreateFlag
	}

	return world
}

// noSlotWorld は、スロットを保持しないリンク worktree です。取得するとスロット 5 になります。
func noSlotWorld() recipeWorld {
	return recipeWorld{
		env: Values{Git: GitLinkedWorktree, InfraNoRecreate: noRecreateFlag},
		acquired: Values{
			Git: GitLinkedWorktree, SlotHeld: true, DBLocal: "wt5_local", DBTest: "wt5_test", SchemaGenDB: "gen_schema_wt5",
			AppProject: "gobp-wt-5", RealtimeTableSuffix: "local_wt5", InfraNoRecreate: noRecreateFlag,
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
	writeRecipeFile(t, filepath.Join(dir, "docker", "database", "sql", "lib", "prepare-database.sql"), "")
	writeRecipeFile(t, filepath.Join(state, "calls"), "")
	writeRecipeFile(t, filepath.Join(state, "env"), RenderEnv(world.env))
	writeRecipeFile(t, filepath.Join(state, "env.released"), RenderEnv(world.released))
	writeRecipeFile(t, filepath.Join(state, "env.acquired"), RenderEnv(world.acquired))
	writeRecipeFile(t, filepath.Join(state, "slot.acquired"), "SLOT=5\nDB_NAME_LOCAL=wt5_local\nDB_NAME_TEST=wt5_test\n")
	if world.slotFile != "" {
		writeSlot(t, dir, world.slotFile)
	}
	for _, marker := range world.markers {
		writeRecipeFile(t, filepath.Join(state, marker), "")
	}

	cmd := exec.CommandContext(t.Context(), makePath, args...) //nolint:gosec // 引数はテストの中の固定値だけ
	cmd.Dir = dir
	// 親の環境を継がない。親の make の MAKEFLAGS と、本物の docker へ届く PATH を持ち込まないため。
	cmd.Env = append([]string{"PATH=" + stubBin(t, root), "HOME=" + dir, "STATE=" + state}, world.environ...)

	output, runErr := cmd.CombinedOutput()

	logged, err := os.ReadFile(filepath.Join(state, "calls")) //nolint:gosec // テストが作った一時ファイル
	require.NoError(t, err)

	calls := strings.Split(string(logged), callEnd)
	realDir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	return recipeResult{dir: realDir, output: string(output), calls: calls[:len(calls)-1], uses: readSlotUses(t, state), err: runErr}
}

func writeRecipeFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), dirPerm))
	require.NoError(t, os.WriteFile(path, []byte(content), filePerm))
}

// stubBin は、偽のコマンドと、レシピが使う本物の小さなコマンドだけを置いたディレクトリを返します。
// 偽のコマンドを試験の中で書くと、並行する fork が書き込み中のまま引き継ぎ、起動が ETXTBSY で失敗し得ます。
func stubBin(t *testing.T, root string) string {
	t.Helper()

	bin := t.TempDir()
	for _, stub := range []string{"go", "docker", "git", "gh", "mkdir"} {
		require.NoError(t, os.Symlink(filepath.Join(root, "internal", "cli", "dbslot", "testdata", "recipebin", stub), filepath.Join(bin, stub)))
	}
	for _, tool := range []string{"sh", "cat", "echo", "grep", "mv", "rm", "sed", "tr", "env", "mktemp", "ln"} {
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

// requireStoppedAfterRelease は、先に並べた解放だけが済み、続くゴールが何も書き込まずに失敗したことを確かめます。
func requireStoppedAfterRelease(t *testing.T, got recipeResult, message string) {
	t.Helper()

	require.Error(t, got.err)
	assert.Contains(t, got.output, message)
	assert.Equal(t, []string{"go[run][./cmd/][db-slot][release]"}, got.writes())
}

// denied は、名前の確認だけが失敗する主 checkout です。
func denied() recipeWorld {
	return withMarkers(mainCheckoutWorld(), "deny-named")
}

func withMarkers(world recipeWorld, markers ...string) recipeWorld {
	world.markers = markers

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
			require.Len(t, got.writes(), 5)
			assert.Contains(t, got.writes()[1], "[-d][wt3_test][-1][-v][ON_ERROR_STOP=1]")
			assert.Contains(t, got.writes()[2], "[-d][wt3_test][-v]")
			assert.Contains(t, got.writes()[3], "[db-migrate-ci-up][DB=wt3_test]")
			assert.Contains(t, got.writes()[4], "[db-seed-ci][DB=wt3_test]")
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
				"go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][test]",
				"go[run][./cmd/][migrate-down][--database][test]",
			}, got.calls)
		})

		t.Run("CI の段数付きの down も、所有を確かめてから走る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-migrate-ci-down-2", "DB=test")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{
				"go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][test]",
				"go[run][./cmd/][migrate-down][--database][test][--steps][2]",
			}, got.calls)
		})

		t.Run("ホストで確かめた down だけが、git の無いコンテナでの確認の省略を渡す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-migrate-down")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[make][db-migrate-ci-down][DB=local][OWNER_FLAGS=--allow-no-git]"))
		})

		t.Run("ホストで確かめた段数付きの down も、確認の省略を渡す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-migrate-down-2")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[make][db-migrate-ci-down-2][DB=local][OWNER_FLAGS=--allow-no-git]"))
		})

		t.Run("渡された省略を、CI の down が確認へ伝える", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-migrate-ci-down", "DB=test", "OWNER_FLAGS=--allow-no-git")
			require.NoError(t, got.err, got.output)
			assert.Contains(t, got.calls, "go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][test][--allow-no-git]")
		})

		t.Run("渡された省略を、CI の段数付きの down も確認へ伝える", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-migrate-ci-down-2", "DB=test", "OWNER_FLAGS=--allow-no-git")
			require.NoError(t, got.err, got.output)
			assert.Contains(t, got.calls, "go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][test][--allow-no-git]")
		})

		t.Run("環境に残った省略は、CI の down が確認へ伝えない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(mainCheckoutWorld(), "OWNER_FLAGS=--allow-no-git"), "db-migrate-ci-down", "DB=test")
			require.NoError(t, got.err, got.output)
			assert.Contains(t, got.calls, "go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][test]")
		})

		t.Run("コラテーションの修正は、DB を渡さなければ主 checkout の local だけに渡る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "sql-fix-collation")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "[make][sql-fix-collation-ci][DB=local]")
		})

		t.Run("コラテーションの修正は、DB を渡さなければスロットの local だけに渡る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "sql-fix-collation")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "[make][sql-fix-collation-ci][DB=wt3_local]")
		})

		t.Run("コラテーションの修正は、渡した自分の DB だけに渡る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "sql-fix-collation", "DB=wt3_test")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "[make][sql-fix-collation-ci][DB=wt3_test]")
		})

		t.Run("CI のコラテーションの修正は、渡した名前を 1 つの引数のまま渡す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "sql-fix-collation-ci", "DB=a b")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{"go[run][./cmd/][fix-collation][--database][a b]"}, got.calls)
		})

		t.Run("無い DB は、渡した名前で作ってから、役割と持ち主と拡張を準備する", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(slotWorld(GitLinkedWorktree), "db-missing"), "db-ensure", "DB=wt3_test")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 3)
			assert.Contains(t, got.writes()[1], "[-c][CREATE DATABASE wt3_test]")
			assert.Contains(t, got.writes()[2], "[-d][wt3_test][-1][-v][ON_ERROR_STOP=1]")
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

		t.Run("DB を作れなければ、役割と持ち主の準備へ進まない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(mainCheckoutWorld(), "db-missing", "create-fails"), "db-ensure")
			require.Error(t, got.err)
			assert.False(t, got.written("[-1]"))
		})

		t.Run("確認の前の表示で、DB の名前をシェルの構文として実行しない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-seed", "DB=`echo ran >&2`")
			requireStopped(t, got, "not owned: `echo ran >&2`")
			assert.NotRegexp(t, `(?m)^ran$`, got.output)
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

		t.Run("スロットの無い worktree では、コラテーションの修正を始めない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, noSlotWorld(), "sql-fix-collation"), "require-db-owner]")
		})

		t.Run("所有しない DB のコラテーションを修正しない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, slotWorld(GitLinkedWorktree), "sql-fix-collation", "DB=local"), "not owned: local")
		})

		t.Run("空の DB は、省略とみなさずコラテーションの修正を止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, mainCheckoutWorld(), "sql-fix-collation", "DB="), "not owned: ")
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
			require.Len(t, got.writes(), 14)
			assert.Contains(t, got.writes()[0], "[db-slot][acquire]")
			assert.Contains(t, got.writes()[3], "[-d][wt5_local][-v]")
			assert.Contains(t, got.writes()[8], "[-d][wt5_test][-v]")
			assert.Contains(t, got.writes()[12], "go SUFFIX=local_wt5[run][./scripts/app/realtime-reset]")
			assert.Equal(t, "go[run][./cmd/][db-slot][heartbeat]", got.writes()[13])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解放の後の作り直しは、手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			requireStoppedAfterRelease(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "db-local-reinit"), foreignLocalMessage)
		})

		t.Run("解放の後の汎用のターゲットは、手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			requireStoppedAfterRelease(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "db-migrate-down"), foreignLocalMessage)
		})

		t.Run("解放の後のコラテーションの修正は、手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			requireStoppedAfterRelease(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "sql-fix-collation"), foreignLocalMessage)
		})

		t.Run("所有を確かめた後に解放しても、続く作り直しは手放した DB に触れない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitMainCheckout), "require-db-owner", "slot-free", "db-test-reinit")
			requireStoppedAfterRelease(t, got, "not owned: wt3_test")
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

		t.Run("db-init は、local と test を順に初期化し、local の側だけ table を消す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-init")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 12)
			assert.Contains(t, got.writes()[1], "[-d][local][-1][-v][ON_ERROR_STOP=1]")
			assert.Contains(t, got.writes()[2], "[db-migrate-ci-down][DB=local]")
			assert.Contains(t, got.writes()[3], "[db-migrate-ci-up][DB=local]")
			assert.Contains(t, got.writes()[4], "[db-seed-ci][DB=local]")
			assert.Contains(t, got.writes()[6], "go SUFFIX=local[run][./scripts/app/realtime-reset]")
			assert.Contains(t, got.writes()[8], "[-d][test][-1][-v][ON_ERROR_STOP=1]")
			assert.Contains(t, got.writes()[9], "[db-migrate-ci-down][DB=test]")
			assert.Contains(t, got.writes()[10], "[db-migrate-ci-up][DB=test]")
			assert.Contains(t, got.writes()[11], "[db-seed-ci][DB=test]")
		})

		t.Run("local の作り直しは、table も消す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-local-reinit")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("realtime-reset"))
		})

		t.Run("test の作り直しは、table を消さない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-test-reinit")
			require.NoError(t, got.err, got.output)
			assert.False(t, got.written("realtime-reset"))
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

// sample-api:begin
func TestSetupRemoveSampleAPIRecipe(t *testing.T) {
	t.Parallel()

	const removal = "go[run][./scripts/setup/remove-sample-api]"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout の本実行は、local の所有を確かめてから撤去の道具を呼ぶ", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "setup-remove-sample-api")
			require.Error(t, got.err)
			assert.Equal(t, []string{"go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][local][--role][local]", removal}, got.calls, got.output)
		})

		t.Run("スロットを持つ worktree の本実行は、自分の local の所有を確かめ、ロックを持ったまま撤去の道具を呼ぶ", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, slotWorld(GitLinkedWorktree), 3), "setup-remove-sample-api")
			require.Error(t, got.err)
			assert.Contains(t, got.uses, slotUseRecord{state: probeHeld, call: "go run ./scripts/setup/remove-sample-api"})
			assert.Equal(t, []string{"go[run][./cmd/][db-slot][hold-slot][--fd][9][--db][wt3_local][--role][local]", removal}, got.calls, got.output)
		})

		t.Run("スロットの無い worktree のプレビューは、所有を確かめずに撤去の道具を呼ぶ", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, noSlotWorld(), "setup-remove-sample-api", "DRY_RUN=1")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{removal + "[--dry-run]"}, got.calls, got.output)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットの無い worktree の本実行は、撤去の道具を呼ぶ前に止まる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, noSlotWorld(), "setup-remove-sample-api")
			requireStopped(t, got, "not owned: local")
			assert.NotContains(t, got.calls, removal)
		})

		t.Run("先に並べたゴールがスロットを解放した本実行も、撤去の道具を呼ぶ前に止まる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "slot-free", "setup-remove-sample-api")
			requireStoppedAfterRelease(t, got, foreignLocalMessage)
			assert.NotContains(t, got.calls, removal)
		})
	})
}

// sample-api:end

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

		t.Run("変数の値の途中の -i を、フラグと取り違えない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "db-local-seed", "DIR=abc -i")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-seed-ci][DB=local]"))
		})

		t.Run("i を含むインクルード先を、-i と取り違えない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "-I", "xix", "db-local-seed")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-seed-ci][DB=local]"))
		})

		t.Run("i を含む長いフラグを、-i と取り違えない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "--no-print-directory", "db-local-seed")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-seed-ci][DB=local]"))
		})

		t.Run("-k と -j では止めない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "-k", "-j2", "db-local-seed")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[db-seed-ci][DB=local]"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-local-reinit"))
		})

		t.Run("汎用のターゲットを断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-reinit"))
		})

		t.Run("ほかの 1 文字のフラグとまとめても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-ki", "db-seed"))
		})

		t.Run("長い名前で書いても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "--ignore-errors", "db-local-seed"))
		})

		t.Run("-k と別々に書いても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-k", "-i", "db-local-seed"))
		})

		t.Run("長いフラグの後ろに書いても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "--no-print-directory", "-i", "db-local-seed"))
		})

		t.Run("インクルード先の後ろに書いても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-I", "inc", "-i", "db-local-seed"))
		})

		t.Run("並列の指定や変数と並べても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "-j2", "db-local-seed", "DIR=x"))
		})

		t.Run("環境の MAKEFLAGS から渡しても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "MAKEFLAGS=ki"), "db-local-seed"))
		})

		t.Run("環境の MAKEFLAGS と -e を重ねても断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "MAKEFLAGS=--ignore-errors"), "-e", "db-local-seed"))
		})

		t.Run("環境の MAKEFLAGS が別のフラグでも、-e と並べた -i を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "MAKEFLAGS=-k"), "-e", "-i", "db-local-seed"))
		})

		t.Run("db-init を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-init"))
		})

		t.Run("db-init-local を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-init-local"))
		})

		t.Run("db-init-test を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "db-init-test"))
		})

		t.Run("スロットの取得を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, noSlotWorld(), "-i", "slot-acquire"))
		})

		t.Run("スロットの解放を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, slotWorld(GitLinkedWorktree), "-i", "slot-free"))
		})

		t.Run("worktree の撤収を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, slotWorld(GitLinkedWorktree), "-i", "slot-release"))
		})

		t.Run("app の停止を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "serve-stop"))
		})

		t.Run("共有インフラの起動を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "infra-up"))
		})

		t.Run("CI のテストを断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "go-test-cover-ci"))
		})
	})
}

// requireIgnoredErrorsRefused は、make -i を、外部のコマンドを 1 つも呼ばずに断ったことを確かめます。
func requireIgnoredErrorsRefused(t *testing.T, got recipeResult) {
	t.Helper()

	requireStopped(t, got, "make -i では実行しません")
	assert.Empty(t, got.calls)
}

func TestSlotRecipes_appProject(t *testing.T) {
	t.Parallel()

	removal := func(got recipeResult) string { return "git GIT_DIR=[worktree][remove][" + got.dir + "]" }

	const (
		resolve = "go[run][./cmd/][db-slot][env]"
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
			assert.Equal(t, []string{resolve, release, "git GIT_DIR=/elsewhere[rev-parse][--local-env-vars]", removal(got)}, got.calls,
				"別のリポジトリを指す GIT_DIR を、削除へ残さない")
		})

		t.Run("スロットの無いリンク worktree も撤収でき、docker には触れない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, noSlotWorld(), "slot-release")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{release, removal(got)}, got.writes())
		})

		t.Run("app を起こす compose は、この worktree のプロジェクトだけを使う", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "realtime-provision")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "[compose][-p][gobp-wt-3]")
		})

		t.Run("リンク worktree からの共有インフラの起動は、動いているコンテナを作り直さない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "infra-up")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 2)
			assert.Contains(t, got.writes()[0], "[up][-d][--wait][--no-recreate]")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解放に失敗したら、worktree を削除しない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(slotWorld(GitLinkedWorktree), "release-fails"), "slot-release")
			require.Error(t, got.err)
			assert.Equal(t, []string{release}, got.writes())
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

			world := slotWorld(GitLinkedWorktree)
			world.env.RealtimeTableSuffix = ""

			requireStopped(t, runRecipe(t, world, "realtime-reset"), noRealtimeMessage)
		})

		t.Run("スロットの無い worktree では、前提の確認を省いても、インフラを起こす前に止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, noSlotWorld(), "-o", "require-db-owner", "realtime-reset"), "realtime-reset]")
		})

		t.Run("インフラを起こせなければ、table を消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(slotWorld(GitLinkedWorktree), "up-fails"), "realtime-reset")
			require.Error(t, got.err)
			assert.True(t, got.written("[dynamodb_local]"))
			assert.False(t, got.written("realtime-reset"))
		})

		t.Run("インフラを起こす間に Realtime の名前を失ったら、table を消さずに止まる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(slotWorld(GitLinkedWorktree), "released-after-env"), "-o", "require-db-owner", "realtime-reset")
			require.Error(t, got.err)
			assert.Contains(t, got.output, noRealtimeMessage)
			assert.False(t, got.written("realtime-reset"))
		})

		t.Run("値を解決できなければ、app を起こさない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(slotWorld(GitLinkedWorktree), "env-fails"), "realtime-provision")
			requireStopped(t, got, "realtime-provision")
		})

		t.Run("値を解決できなければ、共有インフラを起こさない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withMarkers(slotWorld(GitLinkedWorktree), "env-fails"), "infra-up"), "infra-up")
		})
	})
}

func TestGoTestRecipes(t *testing.T) {
	t.Parallel()

	const foreignAppEnvMessage = "所有するテスト用データベースを使えません"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("go-test は、起動時の古い名前ではなく、解放の後に所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "go-test"))
		})

		t.Run("go-test-cached は、起動時の古い名前ではなく、解放の後に所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "go-test-cached"))
		})

		t.Run("go-test-cover-ci は、起動時の古い名前ではなく、解放の後に所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "go-test-cover-ci"))
		})

		t.Run("gen-test-repo は、起動時の古い名前ではなく、解放の後に所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, slotWorld(GitMainCheckout), "slot-free", "gen-test-repo"))
		})

		t.Run("環境に古い名前が残っていても、所有する DB を渡す", func(t *testing.T) {
			t.Parallel()

			world := withEnviron(slotWorld(GitLinkedWorktree), "DB_NAME_LOCAL=wt9_local", "DB_NAME_TEST=wt9_test")

			got := runRecipe(t, world, "go-test")
			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("go LOCAL=wt3_local TEST=wt3_test[test]"))
		})

		t.Run("APP_ENV が local なら、config と同じく local 系として通す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvLocal), "go-test"))
			assert.True(t, config.IsLocalClassEnv(config.EnvLocal))
		})

		t.Run("APP_ENV が ci なら、config と同じく local 系として通す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvCI), "go-test"))
			assert.True(t, config.IsLocalClassEnv(config.EnvCI))
		})

		t.Run("APP_ENV が test なら、config と同じく local 系として通す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvTest), "go-test"))
			assert.True(t, config.IsLocalClassEnv(config.EnvTest))
		})

		t.Run("空の APP_ENV は、未設定と同じに通す", func(t *testing.T) {
			t.Parallel()

			requireTestsOwnDatabases(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="), "go-test"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("APP_ENV が dev なら、テストを起動せずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvDevelopment), "go-test"), foreignAppEnvMessage)
			assert.False(t, config.IsLocalClassEnv(config.EnvDevelopment))
		})

		t.Run("APP_ENV が stg なら、テストを起動せずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvStaging), "go-test"), foreignAppEnvMessage)
			assert.False(t, config.IsLocalClassEnv(config.EnvStaging))
		})

		t.Run("APP_ENV が prd なら、テストを起動せずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvProduction), "go-test"), foreignAppEnvMessage)
			assert.False(t, config.IsLocalClassEnv(config.EnvProduction))
		})

		t.Run("APP_ENV が dast なら、テストを起動せずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvDast), "go-test"), foreignAppEnvMessage)
			assert.False(t, config.IsLocalClassEnv(config.EnvDast))
		})

		t.Run("APP_ENV が 未知の値 なら、テストを起動せずに止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+"unknown"), "go-test"), foreignAppEnvMessage)
			assert.False(t, config.IsLocalClassEnv("unknown"))
		})

		t.Run("所有の確認を前提に持たない go-test-cover-ci も、local 系でない APP_ENV で止める", func(t *testing.T) {
			t.Parallel()

			requireStopped(
				t,
				runRecipe(t, withEnviron(mainCheckoutWorld(), "APP_ENV="+config.EnvDevelopment), "go-test-cover-ci"),
				foreignAppEnvMessage,
			)
			assert.False(t, config.IsLocalClassEnv(config.EnvDevelopment))
		})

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

// requireTestsOwnDatabases は、スロットの無い主 checkout の DB でテストが起動したことを確かめます。
func requireTestsOwnDatabases(t *testing.T, got recipeResult) {
	t.Helper()

	require.NoError(t, got.err, got.output)
	assert.True(t, got.written("go LOCAL=local TEST=test[test]"), strings.Join(got.calls, "\n"))
}

// TestDatabaseRecipes_declarations は、レシピを実行せずに文面を検査します。
func TestDatabaseRecipes_declarations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB を名前で操作するターゲットのうち、確認を省くのは CI の up と seed とコラテーションの修正だけ", func(t *testing.T) {
			t.Parallel()

			guarded, unguarded := databaseTargets(t)
			assert.ElementsMatch(t, []string{"db-migrate-ci-up", "db-migrate-ci-up-%", "db-seed-ci", "sql-fix-collation-ci"}, unguarded)
			assert.ElementsMatch(t, []string{
				"db-drop-tables", "db-reinit", "db-ensure", "db-seed",
				"db-migrate-up", "db-migrate-up-%", "db-migrate-down", "db-migrate-down-%",
				"db-migrate-ci-down", "db-migrate-ci-down-%", "sql-fix-collation",
			}, guarded)
		})

		t.Run("別名は、どれも自分の役割の確認から始まる", func(t *testing.T) {
			t.Parallel()

			local, test := aliasTargets(t)
			assert.ElementsMatch(t, []string{
				"db-local-migrate-up", "db-local-migrate-up-%", "db-local-migrate-down", "db-local-migrate-down-%",
				"db-local-seed", "db-local-reinit", "db-local-ensure",
			}, local)
			assert.ElementsMatch(t, []string{
				"db-test-migrate-up", "db-test-migrate-up-%", "db-test-migrate-down", "db-test-migrate-down-%",
				"db-test-seed", "db-test-reinit", "db-test-ensure",
			}, test)
		})

		t.Run("ターゲット固有の DB を定義しない", func(t *testing.T) {
			t.Parallel()

			assert.NotRegexp(t, `(?m)^[^\t#\n=]+:[ \t]*(override |export )*DB[ \t]*[:+?]*=`, databaseMakefiles(t))
		})
	})
}

// aliasTargets は、local と test の役割の確認から始まる別名を、役割ごとに返します。
func aliasTargets(t *testing.T) ([]string, []string) {
	t.Helper()

	var local, test []string

	alias := regexp.MustCompile(`(?m)^(db-(?:local|test)-[\w%-]+):[^\n]*\n\t@\$\(call require_role_db,\$\((DB_LOCAL\),local|DB_TEST\),test)\); `)
	for _, match := range alias.FindAllStringSubmatch(databaseMakefiles(t), -1) {
		if match[2] == "DB_LOCAL),local" {
			local = append(local, match[1])
		} else {
			test = append(test, match[1])
		}
	}

	return local, test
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
	operation := regexp.MustCompile(`docker compose|tool_run|go run \./cmd/ (migrate|db-seed|fix-collation)|\$\(MAKE\) db-`)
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

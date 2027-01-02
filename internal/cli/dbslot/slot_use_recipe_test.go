package dbslot

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const (
	// helperShareSlot は、引き継いだ記述子に、使用中のロックを付けます（偽の hold-slot が使う）。
	helperShareSlot = "share-slot"
	// helperProbeSlot は、別に開いたファイルで、スロットが使用中かを 1 行で書き出します。
	helperProbeSlot = "probe-slot"

	// goWarmup は、hold_slot が記述子を開く前の go の呼び出しです。
	goWarmup = "go env GOROOT"

	probeHeld = "held"
	probeIdle = "idle"
)

// slotUseRecord は、偽のコマンドが呼ばれたときの、使用中のロックの有無です。
type slotUseRecord struct {
	state string // probeHeld か probeIdle。確かめられなければ、そのエラー
	call  string
}

// slotUseHelper は、レシピの中の偽のコマンドの代わりに、本物のロックを扱います。終了コードを返します。
func slotUseHelper(mode string, args []string) int {
	number, err := strconv.Atoi(args[0])
	if err != nil {
		return 1
	}
	if mode == helperShareSlot {
		if err := syscall.Flock(number, syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
			return 1
		}

		return 0
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return 1
	}
	state := probeHeld
	f, ok, err := NewSlotUseLocks(filepath.Join(home, ".cache", "gobp-slot-use")).TryExclusive(number)
	if err != nil {
		state = err.Error()
	}
	if ok {
		state = probeIdle
		_ = f.Close()
	}
	_, _ = os.Stdout.WriteString(state + "\t" + strings.ReplaceAll(args[1], "\n", " ") + "\n")

	return 0
}

// withSlotUse は、偽のコマンドに本物のロックを付けさせ、呼び出しごとに slot が使用中かを記録させます。
func withSlotUse(t *testing.T, world recipeWorld, slot int) recipeWorld {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)
	// -race の実行ファイルは、正常に終わるときに既定で 1 秒待つ。self は偽のコマンドのたびに起動するので、その待ちを省く。
	world.environ = append([]string{"GORACE=atexit_sleep_ms=0", "USE_LOCKER=" + self, "USE_SLOT=" + strconv.Itoa(slot)}, world.environ...)

	return world
}

func readSlotUses(t *testing.T, state string) []slotUseRecord {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(state, "uses")) //nolint:gosec // テストが作った一時ファイル
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)

	var uses []slotUseRecord
	for line := range strings.Lines(string(content)) {
		use, call, found := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		require.True(t, found, line)
		uses = append(uses, slotUseRecord{state: use, call: call})
	}

	return uses
}

// slotLocks は、レシピが使った置き場所のロックを返します。
func (r recipeResult) slotLocks() *SlotUseLocks {
	return NewSlotUseLocks(filepath.Join(r.dir, ".cache", "gobp-slot-use"))
}

// requireHeldThroughout は、レシピが成功し、最初の hold-slot より前には goWarmup・require-owner・acquire だけが、後にはすべてが使用中のロックの下で動き、
// 書き込みが 1 つ以上あり、終わった後に slot のロックが残らないことを確かめます。
func requireHeldThroughout(t *testing.T, got recipeResult, slot int) {
	t.Helper()

	require.NoError(t, got.err, got.output)
	require.NotEmpty(t, got.writes())

	first := -1
	for i, use := range got.uses {
		if first < 0 {
			if strings.Contains(use.call, "db-slot hold-slot") {
				first = i
			}

			continue
		}
		require.Equal(t, probeHeld, use.state, use.call)
	}
	require.GreaterOrEqual(t, first, 0, "hold-slot を呼んでいない")
	require.Less(t, first, len(got.uses)-1, "hold-slot の後に何も動いていない")
	for _, use := range got.uses[:first] {
		require.True(t, use.call == goWarmup || strings.Contains(use.call, "db-slot require-owner") || strings.Contains(use.call, "db-slot acquire"),
			"ロックの前に動いた: "+use.call)
	}
	requireSlotIdle(t, got.slotLocks(), slot)
}

// requireLastWriteAfterEnsure は、レシピが、db-ensure の 2 つの呼び出しの次に、call を含む書き込みをして失敗したことを確かめます。
func requireLastWriteAfterEnsure(t *testing.T, got recipeResult, call string) {
	t.Helper()

	require.Error(t, got.err)
	require.Len(t, got.writes(), 3, got.output)
	assert.Contains(t, got.writes()[1], "[-1]")
	assert.Contains(t, got.writes()[2], call)
}

func TestSlotUseRecipes(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, args ...string) {
		t.Helper()
		requireHeldThroughout(t, runRecipe(t, withSlotUse(t, slotWorld(GitLinkedWorktree), 3), args...), 3)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前で DB を扱うターゲットは、確認から書き込みの終わりまでロックを持つ", func(t *testing.T) {
			t.Parallel()

			run(t, "db-drop-tables")
			run(t, "db-ensure")
			run(t, "db-seed")
			run(t, "db-migrate-up")
			run(t, "db-migrate-up-2")
			run(t, "db-migrate-down")
			run(t, "db-migrate-down-2")
			run(t, "db-migrate-ci-down")
			run(t, "db-migrate-ci-down-2")
			run(t, "sql-fix-collation")
		})

		t.Run("作り直しは、工程の間もロックを放さない", func(t *testing.T) {
			t.Parallel()

			run(t, "db-reinit")
			run(t, "db-local-reinit")
			run(t, "db-test-reinit")
		})

		t.Run("初期化は、工程の間もロックを放さない", func(t *testing.T) {
			t.Parallel()

			run(t, "db-init")
			run(t, "db-init-local")
			run(t, "db-init-test")
		})

		t.Run("別名も、書き込みの終わりまでロックを持つ", func(t *testing.T) {
			t.Parallel()

			run(t, "db-local-migrate-up")
			run(t, "db-test-migrate-down-2")
			run(t, "db-local-seed")
		})

		t.Run("table の削除は、インフラの起動から削除の終わりまでロックを持つ", func(t *testing.T) {
			t.Parallel()

			run(t, "realtime-reset")
		})

		t.Run("スロットの取得は、取得した番号のロックを、heartbeat まで放さない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, noSlotWorld(), 5), "slot-acquire")

			requireHeldThroughout(t, got, 5)
			assert.Contains(t, got.uses[len(got.uses)-1].call, "db-slot heartbeat")
		})

		t.Run("記述子を開く前に go を呼び、終わりを待たない子にロックを継がせない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, slotWorld(GitLinkedWorktree), 3), "db-init")

			require.NoError(t, got.err, got.output)
			assert.Equal(t, slotUseRecord{state: probeIdle, call: goWarmup}, got.uses[0])
			assert.NotContains(t, strings.Join(got.calls, "\n"), "go with descriptor 9")
		})

		t.Run("取得の make -t は、リースの期限を延ばさない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "-t", "slot-acquire")

			require.NoError(t, got.err, got.output)
			assert.Empty(t, got.writes())
		})

		t.Run("取得の make -n は、リースの期限を延ばさない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "-n", "slot-acquire")

			require.NoError(t, got.err, got.output)
			assert.Empty(t, got.writes())
		})

		t.Run("スロットを持たない主 checkout は、既定のデータベースのロックを持つ", func(t *testing.T) {
			t.Parallel()

			requireHeldThroughout(t, runRecipe(t, withSlotUse(t, mainCheckoutWorld(), defaultSlot), "db-init"), defaultSlot)
		})

		t.Run("コマンド行の SLOT では、ロックの番号を変えられない", func(t *testing.T) {
			t.Parallel()

			run(t, "realtime-reset", "SLOT=")
			run(t, "realtime-reset", "SLOT=7")
		})

		t.Run("環境の SLOT を優先させても、ロックの番号を変えられない", func(t *testing.T) {
			t.Parallel()

			world := withSlotUse(t, withEnviron(slotWorld(GitLinkedWorktree), "SLOT=7"), 3)

			requireHeldThroughout(t, runRecipe(t, world, "-e", "realtime-reset"), 3)
		})

		t.Run("取得の後に並べた table の削除は、取得した番号のロックを持つ", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, noSlotWorld(), 5), "slot-acquire", "realtime-reset")
			require.NoError(t, got.err, got.output)

			last := got.uses[len(got.uses)-1]
			assert.Contains(t, last.call, "realtime-reset")
			assert.Equal(t, probeHeld, last.state)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確認が失敗したら、付けたロックを残さず、後の解放を妨げない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, withMarkers(slotWorld(GitLinkedWorktree), "deny-named"), 3), "db-local-reinit")

			requireStopped(t, got, foreignLocalMessage)
			assert.Contains(t, got.uses[len(got.uses)-1].call, "db-slot hold-slot")
			requireSlotIdle(t, got.slotLocks(), 3)
		})

		t.Run("途中の工程が失敗したら、残りの工程へ進まず、ロックを残さない", func(t *testing.T) {
			t.Parallel()

			world := withSlotUse(t, withMarkers(slotWorld(GitLinkedWorktree), "up-fails"), 3)

			got := runRecipe(t, world, "db-init")

			require.Error(t, got.err)
			assert.True(t, got.written("[db-seed-ci][DB=wt3_local]"))
			assert.False(t, got.written("[DB=wt3_test]"))
			requireSlotIdle(t, got.slotLocks(), 3)
		})

		t.Run("local の初期化は、down が失敗したら、残りの工程へ進まない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, withMarkers(slotWorld(GitLinkedWorktree), "down-fails"), 3), "db-init-local")

			requireLastWriteAfterEnsure(t, got, "[db-migrate-ci-down][DB=wt3_local]")
			requireSlotIdle(t, got.slotLocks(), 3)
		})

		t.Run("test の初期化は、down が失敗したら、残りの工程へ進まない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, withMarkers(slotWorld(GitLinkedWorktree), "down-fails"), 3), "db-init-test")

			requireLastWriteAfterEnsure(t, got, "[db-migrate-ci-down][DB=wt3_test]")
			requireSlotIdle(t, got.slotLocks(), 3)
		})

		t.Run("取得の後の作り直しは、local の削除が失敗したら、残りの工程へ進まない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, withMarkers(noSlotWorld(), "drop-fails"), 5), "slot-acquire")

			require.Error(t, got.err)
			require.Len(t, got.writes(), 4, got.output)
			assert.Contains(t, got.writes()[0], "[db-slot][acquire]")
			assert.Contains(t, got.writes()[3], "[-d][wt5_local][-v]")
			requireSlotIdle(t, got.slotLocks(), 5)
		})

		t.Run("local の作り直しは、削除が失敗したら、残りの工程へ進まない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, withMarkers(slotWorld(GitLinkedWorktree), "drop-fails"), 3), "db-local-reinit")

			requireLastWriteAfterEnsure(t, got, "[-d][wt3_local][-v]")
			requireSlotIdle(t, got.slotLocks(), 3)
		})

		t.Run("役割と持ち主の準備に失敗したら、migration へ進まない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withSlotUse(t, withMarkers(slotWorld(GitLinkedWorktree), "prepare-fails"), 3), "db-init-local")

			require.Error(t, got.err)
			require.Len(t, got.writes(), 2, got.output)
			assert.Contains(t, got.writes()[1], "[-d][wt3_local][-1]")
			requireSlotIdle(t, got.slotLocks(), 3)
		})

		t.Run("ロックのファイルを開けなければ、書き込む前に止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withEnviron(slotWorld(GitLinkedWorktree), "HOME=/dev/null"), "db-seed"), "descriptor 9 is closed")
		})

		t.Run("HOME が空なら、ルートの直下に作らず、書き込む前に止まる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(slotWorld(GitLinkedWorktree), "HOME="), "db-seed")

			requireStopped(t, got, "descriptor 9 is closed")
			assert.NotContains(t, strings.Join(got.calls, "\n"), "mkdir ")
		})

		t.Run("スロットの番号を読み取れなければ、その文字列を使わず、既定のロックだけを開く", func(t *testing.T) {
			t.Parallel()

			world := slotWorld(GitLinkedWorktree)
			world.slotFile = "SLOT=3x\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n"

			got := runRecipe(t, world, "db-seed")

			opened, err := filepath.Glob(filepath.Join(got.slotLocks().dir, "*"))
			require.NoError(t, err)
			assert.Equal(t, []string{filepath.Join(got.slotLocks().dir, "default.lock")}, opened)
		})
	})
}

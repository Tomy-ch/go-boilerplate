package dbslot

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useSlot は、make のターゲットと同じ共有のロックを slot に付けます。戻り値を閉じると外れます。
func useSlot(t *testing.T, locks *SlotUseLocks, slot int) *os.File {
	t.Helper()

	f := openSlot(t, locks, slot)
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB))

	return f
}

// openSlot は、slot のロックのファイルを、ロックを付けずに開きます。
func openSlot(t *testing.T, locks *SlotUseLocks, slot int) *os.File {
	t.Helper()

	f, err := locks.open(slot)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	return f
}

func requireSlotInUse(t *testing.T, locks *SlotUseLocks, slot int) {
	t.Helper()

	_, ok, err := locks.TryExclusive(slot)
	require.NoError(t, err)
	require.False(t, ok)
}

func requireSlotIdle(t *testing.T, locks *SlotUseLocks, slot int) {
	t.Helper()

	f, ok, err := locks.TryExclusive(slot)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, f.Close())
}

// newSlotUse は、dirs の構成の checkout で、slotFile の宣言するスロットを保持する SlotUse を返します。
func newSlotUse(t *testing.T, dirs, slotFile string) *SlotUse {
	t.Helper()

	root := t.TempDir()
	if slotFile != "" {
		writeSlot(t, root, slotFile)
	}
	resolver, _ := newResolver(t, root, probeStub{dirs: dirs})

	return NewSlotUse(resolver, NewSlotUseLocks(t.TempDir()))
}

func TestNewSlotUseLocks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した置き場所を使う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, &SlotUseLocks{dir: "/locks"}, NewSlotUseLocks("/locks"))
		})
	})
}

func TestNewSlotUse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した依存をそのまま保持する", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{})
			locks := NewSlotUseLocks(t.TempDir())

			assert.Equal(t, &SlotUse{resolver: resolver, locks: locks}, NewSlotUse(resolver, locks))
		})
	})
}

func TestSlotUseLocks_TryExclusive(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使っているターゲットが 1 つでも残っていれば、取れなかったことを返す", func(t *testing.T) {
			t.Parallel()

			locks := NewSlotUseLocks(t.TempDir())
			first, second := useSlot(t, locks, 3), useSlot(t, locks, 3)

			requireSlotInUse(t, locks, 3)
			require.NoError(t, first.Close())
			requireSlotInUse(t, locks, 3)
			require.NoError(t, second.Close())
			requireSlotIdle(t, locks, 3)
		})

		t.Run("別のスロットと既定のデータベースのロックとは重ならない", func(t *testing.T) {
			t.Parallel()

			locks := NewSlotUseLocks(t.TempDir())
			useSlot(t, locks, 3)

			requireSlotIdle(t, locks, 4)
			requireSlotIdle(t, locks, defaultSlot)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックのファイルを開けなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "wt3.lock"), dirPerm))

			_, ok, err := NewSlotUseLocks(dir).TryExclusive(3)

			require.ErrorContains(t, err, "failed to open the slot-use lock")
			assert.False(t, ok)
		})
	})
}

func TestSlotUseLocks_open(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットごとのファイルを、無い置き場所ごと作る", func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "cache", "locks")

			openSlot(t, NewSlotUseLocks(dir), 12)

			assert.FileExists(t, filepath.Join(dir, "wt12.lock"))
		})
	})
}

func TestSlotUse_Hold(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持するスロットのロックを、渡した側が閉じるまで残す", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)
			f := openSlot(t, use.locks, 3)

			require.NoError(t, use.Hold(t.Context(), int(f.Fd()), OwnerCheck{}))

			requireSlotInUse(t, use.locks, 3)
			require.NoError(t, f.Close())
			requireSlotIdle(t, use.locks, 3)
		})

		t.Run("ほかのターゲットが使っていても、待たずに重ねて使える", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)
			useSlot(t, use.locks, 3)

			require.NoError(t, use.Hold(t.Context(), int(openSlot(t, use.locks, 3).Fd()), OwnerCheck{}))
		})

		t.Run("スロットを持たない主 checkout は、既定のデータベースのロックを使う", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, mainCheckoutDirs, "")
			database := "local"

			err := use.Hold(t.Context(), int(openSlot(t, use.locks, defaultSlot).Fd()), OwnerCheck{Database: &database, Role: "local"})

			require.NoError(t, err)
			requireSlotInUse(t, use.locks, defaultSlot)
		})

		t.Run("所有を確かめるときには、もうロックを持っている", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotThreeFile)
			locks := NewSlotUseLocks(t.TempDir())
			checked := false
			resolver, _ := newResolverWithLease(t, root, probeStub{dirs: linkedWorktreeDirs}, &LeaseProbe{
				OwnedBySelf: func(int) (bool, error) {
					checked = true
					requireSlotInUse(t, locks, 3)

					return true, nil
				},
			})

			require.NoError(t, NewSlotUse(resolver, locks).Hold(t.Context(), int(openSlot(t, locks, 3).Fd()), OwnerCheck{}))

			assert.True(t, checked)
		})

		t.Run("git の無いコンテナでは、記述子が無くても通す", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed, hasGitEntry: true})
			use := NewSlotUse(resolver, NewSlotUseLocks(t.TempDir()))

			require.NoError(t, use.Hold(t.Context(), -1, OwnerCheck{AllowNoGit: true}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得か解放の途中なら、所有を確かめる前に断る", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, "")
			lock, ok, err := use.locks.TryExclusive(3)
			require.NoError(t, err)
			require.True(t, ok)
			defer func() { _ = lock.Close() }()

			require.ErrorIs(t, use.Hold(t.Context(), int(openSlot(t, use.locks, 3).Fd()), OwnerCheck{}), errSlotChanging)
		})

		t.Run("所有しなければ断り、記述子が開いたままでも、ロックを残さない", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)
			database := "local"

			err := use.Hold(t.Context(), int(openSlot(t, use.locks, 3).Fd()), OwnerCheck{Database: &database})

			require.ErrorIs(t, err, errForeignDatabase)
			requireSlotIdle(t, use.locks, 3)
		})

		t.Run("別のスロットのロックのファイルなら断り、そのロックも残さない", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)

			require.ErrorIs(t, use.Hold(t.Context(), int(openSlot(t, use.locks, 4).Fd()), OwnerCheck{}), errSlotUseFD)

			requireSlotIdle(t, use.locks, 4)
		})

		t.Run("開いていない番号は断る", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)

			require.ErrorIs(t, use.Hold(t.Context(), -1, OwnerCheck{}), errSlotUseFD)
		})

		t.Run("git が在れば、--allow-no-git でもロックを省かない", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)

			require.ErrorIs(t, use.Hold(t.Context(), -1, OwnerCheck{AllowNoGit: true}), errSlotUseFD)
		})

		t.Run("ロックを付けられない種類の記述子は断る", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer func() { _ = r.Close() }()
			defer func() { _ = w.Close() }()

			require.ErrorIs(t, use.Hold(t.Context(), int(w.Fd()), OwnerCheck{}), errSlotUseFD)
		})
	})
}

func TestSlotUse_requireHeld(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使うスロットのロックのファイルを開けなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)
			require.NoError(t, os.Mkdir(filepath.Join(use.locks.dir, "wt3.lock"), dirPerm))

			err := use.requireHeld(t.Context(), openSlot(t, use.locks, 4), OwnerCheck{})

			require.ErrorContains(t, err, "failed to open the slot-use lock")
		})

		t.Run("渡された記述子を調べられなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, slotThreeFile)
			f := openSlot(t, use.locks, 3)
			require.NoError(t, f.Close())

			err := use.requireHeld(t.Context(), f, OwnerCheck{})

			require.ErrorContains(t, err, "failed to inspect the inherited lock")
		})
	})
}

func TestSlotUse_SwitchSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout では、切り替えが終わるまで既定のデータベースを使わせず、終われば放す", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, mainCheckoutDirs, "")
			switched := false

			require.NoError(t, use.SwitchSlot(t.Context(), func(context.Context) error {
				switched = true
				requireSlotInUse(t, use.locks, defaultSlot)

				return nil
			}))

			assert.True(t, switched)
			requireSlotIdle(t, use.locks, defaultSlot)
		})

		t.Run("リンク worktree は、主 checkout のターゲットが動いていても切り替える", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, linkedWorktreeDirs, "")
			useSlot(t, use.locks, defaultSlot)

			err := use.SwitchSlot(t.Context(), func(context.Context) error { return errBoom })

			require.ErrorIs(t, err, errBoom)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定のデータベースをターゲットが使っていれば、切り替えない", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, mainCheckoutDirs, "")
			useSlot(t, use.locks, defaultSlot)

			err := use.SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("ターゲットの途中で切り替えた")

				return nil
			})

			require.ErrorIs(t, err, errSlotInUse)
		})

		t.Run("git の構成を読み取れなければ、切り替えない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			err := NewSlotUse(resolver, nil).SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("確かめられないまま切り替えた")

				return nil
			})

			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})

		t.Run("ロックを確かめられなければ、切り替えない", func(t *testing.T) {
			t.Parallel()

			use := newSlotUse(t, mainCheckoutDirs, "")
			require.NoError(t, os.Mkdir(filepath.Join(use.locks.dir, "default.lock"), dirPerm))

			err := use.SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("確かめられないまま切り替えた")

				return nil
			})

			require.ErrorContains(t, err, "failed to open the slot-use lock")
		})
	})
}

func Test_slotUseName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットの番号と既定を、違う名前にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "wt3", slotUseName(3))
			assert.Equal(t, "default", slotUseName(defaultSlot))
		})
	})
}

package dbslot

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRegistry(t *testing.T, owner string, now time.Time) *Registry {
	t.Helper()
	r := NewRegistry(t.TempDir(), owner, "branch", 30*time.Minute, 8, func() time.Time { return now })
	require.NoError(t, r.EnsureDir())
	return r
}

// acquireFresh は、slot を r の owner でリースします（meta は書かない）。
func acquireFresh(t *testing.T, r *Registry, slot int) {
	t.Helper()

	taken, err := r.TryAcquireFresh(slot)
	require.NoError(t, err)
	require.True(t, taken)
}

// breakMeta は、slot の meta をディレクトリに替え、在るのに読み取れない状態にします。
func breakMeta(t *testing.T, r *Registry, slot int) {
	t.Helper()

	require.NoError(t, os.RemoveAll(r.metaPath(slot)))
	require.NoError(t, os.MkdirAll(r.metaPath(slot), dirPerm))
}

// skipIfRoot は、権限で失敗を起こすケースを、権限の効かない root では飛ばします。
func skipIfRoot(t *testing.T) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root では権限による失敗を再現できない")
	}
}

// lockUndeletable は、slot のロックを、移動はできるが中身を消せない状態にします。
func lockUndeletable(t *testing.T, r *Registry, slot int) {
	t.Helper()

	sub := filepath.Join(r.lockDir(slot), "sub")
	require.NoError(t, os.MkdirAll(filepath.Join(sub, "child"), dirPerm))
	require.NoError(t, os.Chmod(sub, 0o500)) //nolint:gosec // 書き込みを塞ぐための権限
	t.Cleanup(func() {
		leftovers, _ := filepath.Glob(filepath.Join(r.dir, "*", "sub"))
		for _, dir := range leftovers {
			_ = os.Chmod(dir, dirPerm) //nolint:gosec // ディレクトリに入るには実行の権限が要る
		}
	})
}

// freezeDir は、dir の中のものを動かすことも消すこともできなくします。
func freezeDir(t *testing.T, dir string) {
	t.Helper()

	require.NoError(t, os.Chmod(dir, 0o500))         //nolint:gosec // 書き込みを塞ぐための権限
	t.Cleanup(func() { _ = os.Chmod(dir, dirPerm) }) //nolint:gosec // ディレクトリに入るには実行の権限が要る
}

func TestRegistry_TryAcquireFresh(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未使用スロットは最初の1回だけ取得でき、2回目は失敗する", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))

			acquireFresh(t, r, 1)

			taken, err := r.TryAcquireFresh(1)
			require.NoError(t, err)
			assert.False(t, taken)
		})

		t.Run("並行取得でも成功は1つだけ（二重リースしない）", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))

			const n = 20
			var wg sync.WaitGroup
			var mu sync.Mutex
			wins := 0
			wg.Add(n)
			for range n {
				go func() {
					defer wg.Done()
					if taken, err := r.TryAcquireFresh(1); err == nil && taken {
						mu.Lock()
						wins++
						mu.Unlock()
					}
				}()
			}
			wg.Wait()

			assert.Equal(t, 1, wins)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得済み以外の理由で作れなければ、使用中とは扱わずエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := NewRegistry(filepath.Join(t.TempDir(), "missing"), "/w/a", "b", time.Minute, 8, nil)

			taken, err := r.TryAcquireFresh(1)

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.False(t, taken)
		})
	})
}

func TestRegistry_IsStale(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自 worktree の保持スロットは stale 扱いしない", func(t *testing.T) {
			t.Parallel()

			now := time.Unix(10_000, 0)
			r := newTestRegistry(t, "/w/self", now)
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))

			// TTL を大きく超えて時間が進んでも、owner が自分なら stale ではない。
			r2 := NewRegistry(r.dir, "/w/self", "b", 30*time.Minute, 8, func() time.Time { return now.Add(time.Hour) })
			assert.False(t, r2.IsStale(1))
		})

		t.Run("他 worktree の保持スロットは heartbeat が TTL 超過なら stale", func(t *testing.T) {
			t.Parallel()

			now := time.Unix(10_000, 0)
			owner := newTestRegistry(t, "/w/other", now)
			acquireFresh(t, owner, 1)
			require.NoError(t, owner.WriteMeta(1))

			// 別 worktree から見て、TTL(30分)以内は非 stale、超過で stale。
			viewer := NewRegistry(owner.dir, "/w/me", "b", 30*time.Minute, 8, func() time.Time { return now.Add(29 * time.Minute) })
			assert.False(t, viewer.IsStale(1))

			viewerLate := NewRegistry(owner.dir, "/w/me", "b", 30*time.Minute, 8, func() time.Time { return now.Add(31 * time.Minute) })
			assert.True(t, viewerLate.IsStale(1))
		})

		t.Run("meta が無いスロットは stale 扱い", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))
			assert.True(t, r.IsStale(5))
		})

		t.Run("heartbeat 欠落 meta（他 owner）は stale 扱い", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/me", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			// heartbeat を持たない他 owner の meta を直接書く。
			require.NoError(t, os.WriteFile(r.metaPath(1), []byte("owner=/w/other\nbranch=b\nslot=1\n"), 0o600))

			assert.True(t, r.IsStale(1))
		})

		t.Run("空の meta は stale 扱い", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/me", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), nil, 0o600))

			assert.True(t, r.IsStale(1))
		})

		t.Run("在るのに読み取れない meta は、期限内かもしれないので stale 扱いしない", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/me", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			breakMeta(t, r, 1)

			assert.False(t, r.IsStale(1))
		})

		t.Run("owner が欠けていても、期限内の heartbeat があれば stale 扱いしない", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/me", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), []byte("heartbeat=1000\nslot=1\n"), 0o600))

			assert.False(t, r.IsStale(1))
		})

		t.Run("heartbeat が数値でない meta（他 owner）は stale 扱い", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/me", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), []byte("owner=/w/other\nheartbeat=abc\n"), 0o600))

			assert.True(t, r.IsStale(1))
		})
	})
}

func TestRegistry_TryReclaim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("stale スロットを並行回収しても占有権を得るのは1つだけ", func(t *testing.T) {
			t.Parallel()

			now := time.Unix(10_000, 0)
			// 他 worktree が古い heartbeat で保持中の状態を作る。
			owner := newTestRegistry(t, "/w/other", now)
			acquireFresh(t, owner, 1)
			require.NoError(t, owner.WriteMeta(1))

			late := now.Add(time.Hour)
			const n = 20
			var wg sync.WaitGroup
			var mu sync.Mutex
			wins := 0
			wg.Add(n)
			for i := range n {
				id := i
				go func() {
					defer wg.Done()
					// 各 goroutine は別 worktree（別 owner）としてオーケストレータと同じ scan lock + claim +
					// WriteMeta を行う。flock で直列化され、最初の1つだけが占有権を得る。
					ownerPath := "/w/me/" + strconv.Itoa(id)
					r := NewRegistry(owner.dir, ownerPath, "b", 30*time.Minute, 8, func() time.Time { return late })
					unlock, err := r.Lock()
					if err != nil {
						return
					}
					defer unlock()
					if !r.IsStale(1) {
						return
					}
					if ok, err := r.TryReclaim(1); err == nil && ok {
						_ = r.WriteMeta(1)
						mu.Lock()
						wins++
						mu.Unlock()
					}
				}()
			}
			wg.Wait()

			assert.Equal(t, 1, wins)
		})

		t.Run("対象スロットが存在しなければ false（先取り/消失）", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))
			ok, err := r.TryReclaim(7)

			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古いロックを動かせなければ、使用中とみなさずエラーを返し、リースを残す", func(t *testing.T) {
			t.Parallel()

			skipIfRoot(t)
			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))
			freezeDir(t, r.dir)

			_, err := r.TryReclaim(1)

			require.ErrorContains(t, err, "failed to reclaim stale slot 1")
			assert.FileExists(t, r.metaPath(1))
		})
	})
}

func TestRegistry_LiveOthers(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_000_000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳が無ければ空を返し、台帳を作らない", func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "pool")
			got, err := NewRegistry(dir, "/w/self", "b", time.Minute, 8, nil).LiveOthers()

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.NoDirExists(t, dir)
		})

		t.Run("スロット数の上限を超える番号も含めて、他 worktree の期限内のリースだけを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			leaseAt(t, r.dir, "/w/self", 1, now)
			leaseAt(t, r.dir, "/w/expired", 2, now.Add(-31*time.Minute))
			leaseAt(t, r.dir, "/w/live", 3, now.Add(-29*time.Minute))
			leaseAt(t, r.dir, "/w/far", 99, now)
			require.NoError(t, os.Mkdir(r.lockDir(5)+".aside.1.1", dirPerm))

			got, err := r.LiveOthers()
			require.NoError(t, err)

			owners := make(map[int]string, len(got))
			for _, m := range got {
				owners[m.Slot] = m.Owner
			}
			assert.Equal(t, map[int]string{3: "/w/live", 99: "/w/far"}, owners)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み取れない記録があれば、読めたリースと一緒にエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			leaseAt(t, r.dir, "/w/live", 1, now)
			breakMeta(t, leaseAt(t, r.dir, "/w/broken", 2, now), 2)

			got, err := r.LiveOthers()
			require.ErrorIs(t, err, errLeaseUnreadable)
			require.ErrorContains(t, err, "slot 2")
			require.Len(t, got, 1)
			assert.Equal(t, "/w/live", got[0].Owner)
		})

		t.Run("取得の途中のスロットがあれば、読めたリースと一緒にエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			leaseAt(t, r.dir, "/w/live", 1, now)
			acquireFresh(t, r, 2)

			got, err := r.LiveOthers()
			require.ErrorIs(t, err, fs.ErrNotExist)
			require.Len(t, got, 1)
			assert.Equal(t, "/w/live", got[0].Owner)
		})

		t.Run("番号として大きすぎる名前はエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			require.NoError(t, os.Mkdir(filepath.Join(r.dir, "slot-99999999999999999999.lock"), dirPerm))

			_, err := r.LiveOthers()
			require.ErrorContains(t, err, "unexpected slot lock")
		})

		t.Run("台帳がディレクトリでなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "pool")
			require.NoError(t, os.WriteFile(path, nil, filePerm))

			_, err := NewRegistry(path, "/w/self", "b", time.Minute, 8, nil).LiveOthers()
			require.ErrorContains(t, err, "failed to read pool dir")
		})
	})
}

func TestRegistry_Leases(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_000_000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳が無ければ空を返し、台帳を作らない", func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "pool")
			got, err := NewRegistry(dir, "/w/self", "b", time.Minute, 8, nil).Leases()

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.NoDirExists(t, dir)
		})

		t.Run("自分・期限切れ・上限を超える番号・読み取れない記録も含めて、すべて返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			leaseAt(t, r.dir, "/w/self", 1, now)
			leaseAt(t, r.dir, "/w/expired", 2, time.Unix(1, 0))
			leaseAt(t, r.dir, "/w/far", 99, now)
			acquireFresh(t, r, 3)
			require.NoError(t, os.Mkdir(r.lockDir(5)+".aside.1.1", dirPerm))

			got, err := r.Leases()
			require.NoError(t, err)

			owners := make(map[int]string, len(got))
			for _, m := range got {
				owners[m.Slot] = m.Owner
			}
			assert.Equal(t, map[int]string{1: "/w/self", 2: "/w/expired", 3: "", 99: "/w/far"}, owners)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号を読み取れないリースが在れば、空とみなさずエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			require.NoError(t, os.Mkdir(filepath.Join(r.dir, "slot-99999999999999999999.lock"), dirPerm))

			_, err := r.Leases()
			require.ErrorContains(t, err, "unexpected slot lock")
		})
	})
}

func TestRegistry_leasedSlots(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットのロックの番号だけを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1_000_000, 0))
			acquireFresh(t, r, 2)
			require.NoError(t, os.Mkdir(filepath.Join(r.dir, "slot-x.lock"), dirPerm))
			require.NoError(t, os.Mkdir(r.lockDir(5)+".aside.1.1", dirPerm))

			got, err := r.leasedSlots()

			require.NoError(t, err)
			assert.Equal(t, []int{2}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号を読み取れない名前があれば、読めた番号と一緒にエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1_000_000, 0))
			acquireFresh(t, r, 2)
			require.NoError(t, os.Mkdir(filepath.Join(r.dir, "slot-99999999999999999999.lock"), dirPerm))

			got, err := r.leasedSlots()

			require.ErrorContains(t, err, "unexpected slot lock")
			assert.Equal(t, []int{2}, got)
		})
	})
}

func TestRegistry_at(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場所だけを替えたものを返し、元は変えない", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1_000_000, 0))
			before := r.dir

			moved := r.at("/elsewhere")

			assert.Equal(t, "/elsewhere", moved.dir)
			assert.Equal(t, r.owner, moved.owner)
			assert.Equal(t, r.maxSlots, moved.maxSlots)
			assert.Equal(t, before, r.dir)
		})
	})
}

func TestRegistry_Location(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中のリンクを解いた絶対パスを返す", func(t *testing.T) {
			t.Parallel()

			parent := realTempDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(parent, "pool"), dirPerm))
			link := filepath.Join(realTempDir(t), "alias")
			require.NoError(t, os.Symlink(parent, link))

			got, err := NewRegistry(filepath.Join(link, "pool"), "/w/self", "b", time.Minute, 8, nil).Location()

			require.NoError(t, err)
			assert.Equal(t, filepath.Join(parent, "pool"), got)
		})

		t.Run("相対パスは、いまのフォルダからの絶対パスにする", func(t *testing.T) {
			t.Parallel()

			cwd, err := os.Getwd()
			require.NoError(t, err)
			want, err := filepath.EvalSymlinks(cwd)
			require.NoError(t, err)

			got, err := NewRegistry(".", "/w/self", "b", time.Minute, 8, nil).Location()

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フォルダが無ければエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := NewRegistry(filepath.Join(t.TempDir(), "gone"), "/w/self", "b", time.Minute, 8, nil).Location()

			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func TestRegistry_readLease(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_000_000, 0)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持者と heartbeat を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			leaseAt(t, r.dir, "/w/other", 1, now)

			got, err := r.readLease(1)
			require.NoError(t, err)
			assert.Equal(t, Meta{Owner: "/w/other", Branch: "b", Heartbeat: now, Slot: 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得の途中で meta がまだ無ければエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			acquireFresh(t, r, 1)

			_, err := r.readLease(1)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("meta が通常のファイルでなければ、開かずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			breakMeta(t, r, 1)

			_, err := r.readLease(1)
			require.ErrorIs(t, err, errLeaseUnreadable)
		})

		t.Run("heartbeat が無ければエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), []byte("owner=/w/other\n"), filePerm))

			_, err := r.readLease(1)
			require.ErrorIs(t, err, errLeaseUnreadable)
		})

		t.Run("heartbeat が数でなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), []byte("owner=/w/other\nheartbeat=broken\n"), filePerm))

			_, err := r.readLease(1)
			require.ErrorIs(t, err, errLeaseUnreadable)
		})

		t.Run("保持者が無ければエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", now)
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), []byte("heartbeat=1000000\n"), filePerm))

			_, err := r.readLease(1)
			require.ErrorIs(t, err, errLeaseUnreadable)
		})

		t.Run("meta を読む権限が無ければエラーを返す", func(t *testing.T) {
			t.Parallel()
			skipIfRoot(t)

			r := newTestRegistry(t, "/w/self", now)
			leaseAt(t, r.dir, "/w/other", 1, now)
			require.NoError(t, os.Chmod(r.metaPath(1), 0))

			_, err := r.readLease(1)
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func TestRegistry_Release(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを消し、退避先も残さない", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))

			leftover, err := r.Release(1)

			require.NoError(t, err)
			assert.Empty(t, leftover)
			entries, err := os.ReadDir(r.dir)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})

		t.Run("退避先を消せなくても解放は成功し、消し残した場所を返す", func(t *testing.T) {
			t.Parallel()

			skipIfRoot(t)
			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			lockUndeletable(t, r, 1)

			leftover, err := r.Release(1)

			require.NoError(t, err)
			assert.DirExists(t, leftover)
			assert.False(t, r.Exists(1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックが無ければ、解放したことにせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))

			_, err := r.Release(1)

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("ロックを動かせなければ、リースの内容を変えずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			skipIfRoot(t)
			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))
			before, _ := r.ReadMeta(1)
			freezeDir(t, r.dir)

			_, err := r.Release(1)

			require.ErrorContains(t, err, "failed to remove slot lock")
			after, ok := r.ReadMeta(1)
			require.True(t, ok)
			assert.Equal(t, before, after)
		})
	})
}

func TestRegistry_Exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得済みスロットは true、未取得スロットは false", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))
			acquireFresh(t, r, 1)

			assert.True(t, r.Exists(1))
			assert.False(t, r.Exists(2))
		})

		t.Run("解放後は false になる", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))
			_, err := r.Release(1)
			require.NoError(t, err)

			assert.False(t, r.Exists(1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックと同名のファイルはディレクトリでないため false", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/a", time.Unix(1000, 0))
			require.NoError(t, os.WriteFile(r.lockDir(1), []byte("not a dir"), 0o600))

			assert.False(t, r.Exists(1))
		})
	})
}

func TestRegistry_MaxSlots(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成時に渡したスロット数を返す", func(t *testing.T) {
			t.Parallel()

			r := NewRegistry("/pool", "/w/a", "b", time.Minute, 4, nil)

			assert.Equal(t, 4, r.MaxSlots())
		})
	})
}

func TestRegistry_OwnedBySelf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自分が meta を書いたスロットは true", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))

			owned, err := r.OwnedBySelf(1)
			require.NoError(t, err)
			assert.True(t, owned)
		})

		t.Run("別 worktree が meta を書いたスロットは false", func(t *testing.T) {
			t.Parallel()

			now := time.Unix(1000, 0)
			owner := newTestRegistry(t, "/w/other", now)
			acquireFresh(t, owner, 1)
			require.NoError(t, owner.WriteMeta(1))

			viewer := NewRegistry(owner.dir, "/w/me", "b", 30*time.Minute, 8, func() time.Time { return now })
			owned, err := viewer.OwnedBySelf(1)
			require.NoError(t, err)
			assert.False(t, owned)
		})

		t.Run("meta が無いスロットは false", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)

			owned, err := r.OwnedBySelf(1)
			require.NoError(t, err)
			assert.False(t, owned)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るのに読み取れない meta は、保持なしとせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			breakMeta(t, r, 1)

			_, err := r.OwnedBySelf(1)

			require.ErrorContains(t, err, "cannot tell who holds slot 1")
		})
	})
}

func TestRegistry_LeaseHolder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自分が meta を書いたスロットは自分の保持", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))

			holder, err := r.LeaseHolder(1)

			require.NoError(t, err)
			assert.Equal(t, HolderSelf, holder)
		})

		t.Run("別 worktree が meta を書いたスロットは他者の保持", func(t *testing.T) {
			t.Parallel()

			owner := newTestRegistry(t, "/w/other", time.Unix(1000, 0))
			acquireFresh(t, owner, 1)
			require.NoError(t, owner.WriteMeta(1))
			r := NewRegistry(owner.dir, "/w/me", "b", 30*time.Minute, 8, nil)

			holder, err := r.LeaseHolder(1)

			require.NoError(t, err)
			assert.Equal(t, HolderOther, holder)
		})

		t.Run("meta の無いスロットは、自分の保持ではなく記録なし", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)

			holder, err := r.LeaseHolder(1)

			require.NoError(t, err)
			assert.Equal(t, HolderNone, holder)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るのに読み取れない meta は、記録なしとせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			breakMeta(t, r, 1)

			_, err := r.LeaseHolder(1)

			require.ErrorContains(t, err, "cannot tell who holds slot 1")
		})

		t.Run("持ち主の書かれていない meta は、他者の保持とせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, os.WriteFile(r.metaPath(1), nil, 0o600))

			_, err := r.LeaseHolder(1)

			require.ErrorIs(t, err, errNoOwner)
		})
	})
}

func TestRegistry_readMeta(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出した owner と heartbeat を返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			require.NoError(t, r.WriteMeta(1))

			m, err := r.readMeta(1)

			require.NoError(t, err)
			assert.Equal(t, "/w/self", m.Owner)
			assert.Equal(t, int64(1000), m.Heartbeat.Unix())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("meta が無ければ os.ErrNotExist を返す", func(t *testing.T) {
			t.Parallel()

			_, err := newTestRegistry(t, "/w/self", time.Unix(1000, 0)).readMeta(1)

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("在るのに読み取れなければ os.ErrNotExist 以外のエラーを返す", func(t *testing.T) {
			t.Parallel()

			r := newTestRegistry(t, "/w/self", time.Unix(1000, 0))
			acquireFresh(t, r, 1)
			breakMeta(t, r, 1)

			_, err := r.readMeta(1)

			require.Error(t, err)
			require.NotErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func TestRegistry_lockDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("プールディレクトリ直下の slot-<N>.lock を指す", func(t *testing.T) {
			t.Parallel()

			r := NewRegistry("/pool", "/w/a", "b", time.Minute, 8, nil)

			assert.Equal(t, "/pool/slot-3.lock", r.lockDir(3))
		})
	})
}

func TestRegistry_metaPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックディレクトリ内の meta を指す", func(t *testing.T) {
			t.Parallel()

			r := NewRegistry("/pool", "/w/a", "b", time.Minute, 8, nil)

			assert.Equal(t, "/pool/slot-3.lock/meta", r.metaPath(3))
		})
	})
}

func TestRegistry_asideDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックと同じ場所に、呼ぶたびに違う名前を返す", func(t *testing.T) {
			t.Parallel()

			r := NewRegistry("/pool", "/w/a", "b", time.Minute, 8, nil)

			first, second := r.asideDir(3), r.asideDir(3)

			assert.True(t, strings.HasPrefix(first, "/pool/slot-3.lock.aside."), first)
			assert.NotEqual(t, first, second)
		})
	})
}

func Test_replaceFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いている読み手には古い内容を見せたまま、0600 の新しい内容へ替える", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "meta")
			require.NoError(t, os.WriteFile(path, []byte("old"), filePerm))
			reader, err := os.Open(path) //nolint:gosec // テスト内の固定パス
			require.NoError(t, err)
			t.Cleanup(func() { _ = reader.Close() })

			require.NoError(t, replaceFile(path, []byte("new")))

			before, err := io.ReadAll(reader)
			require.NoError(t, err)
			assert.Equal(t, "old", string(before))
			after, err := os.ReadFile(path) //nolint:gosec // テスト内の固定パス
			require.NoError(t, err)
			assert.Equal(t, "new", string(after))
			fi, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Len(t, entries, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き換えられなければエラーを返し、一時ファイルを残さない", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "meta")
			require.NoError(t, os.Mkdir(path, dirPerm))

			require.Error(t, replaceFile(path, []byte("new")))

			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Len(t, entries, 1)
		})
	})
}

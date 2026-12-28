package dbslot

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	mock_dbslot "go-boilerplate/internal/cli/dbslot/mock"
	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var errBoom = xerrors.New("boom")

// writerFunc は、関数を io.Writer として扱う。
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// fillSlots は、全スロットを別 owner の非 stale リースで埋める。
func fillSlots(t *testing.T, dir string, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		r := NewRegistry(dir, "/w/other", "b", 30*time.Minute, n, func() time.Time { return time.Unix(1_000_000, 0) })
		acquireFresh(t, r, i)
		require.NoError(t, r.WriteMeta(i))
	}
}

func newMockPool(t *testing.T, root, appEnv string) (*Pool, *mock_dbslot.MockDBAdmin, *mock_dbslot.MockCompose) {
	t.Helper()
	ctrl := gomock.NewController(t)
	admin := mock_dbslot.NewMockDBAdmin(ctrl)
	comp := mock_dbslot.NewMockCompose(ctrl)
	reg := NewRegistry(t.TempDir(), root, "branch", 30*time.Minute, 8, func() time.Time { return time.Unix(1_000_000, 0) })
	cfg := Config{
		Root: root, SharedProject: "gobp-shared",
		APIBasePort: 8080, MockAuthBase: 4000, DlvBase: 2345, PprofBase: 6060,
		APPEnv: appEnv,
	}
	return NewPool(
		reg,
		PoolLocks{SchemaGen: NewSchemaGenLocks(t.TempDir()), SlotUse: NewSlotUseLocks(t.TempDir())},
		admin,
		comp,
		cfg,
		io.Discard,
		io.Discard,
	), admin, comp
}

// newMockPoolWithLog は、レジストリの置き場所を指定でき、ログ出力を呼び出し側へ渡す Pool を返す
// （ログ文言を検証するケース用）。
func newMockPoolWithLog(t *testing.T, root, poolDir string,
) (*Pool, *mock_dbslot.MockCompose, *bytes.Buffer) {
	t.Helper()
	ctrl := gomock.NewController(t)
	admin := mock_dbslot.NewMockDBAdmin(ctrl)
	comp := mock_dbslot.NewMockCompose(ctrl)
	reg := NewRegistry(poolDir, root, "branch", 30*time.Minute, 8, func() time.Time { return time.Unix(1_000_000, 0) })
	cfg := Config{
		Root: root, SharedProject: "gobp-shared",
		APIBasePort: 8080, MockAuthBase: 4000, DlvBase: 2345, PprofBase: 6060,
	}
	logbuf := &bytes.Buffer{}

	return NewPool(
		reg,
		PoolLocks{SchemaGen: NewSchemaGenLocks(t.TempDir()), SlotUse: NewSlotUseLocks(t.TempDir())},
		admin,
		comp,
		cfg,
		io.Discard,
		logbuf,
	), comp, logbuf
}

// expectSlotDBs は、指定スロットの DB 作成/設定呼び出しを期待に登録する。
func expectSlotDBs(admin *mock_dbslot.MockDBAdmin, slot string) {
	admin.EXPECT().EnsureDatabase(gomock.Any(), "wt"+slot+"_local").Return(nil)
	admin.EXPECT().SetupDatabase(gomock.Any(), "wt"+slot+"_local").Return(nil)
	admin.EXPECT().EnsureDatabase(gomock.Any(), "wt"+slot+"_test").Return(nil)
	admin.EXPECT().SetupDatabase(gomock.Any(), "wt"+slot+"_test").Return(nil)
}

// expectIdle は、指定スロットの app コンテナも DB 接続も無いという応答を期待に登録する。
func expectIdle(admin *mock_dbslot.MockDBAdmin, comp *mock_dbslot.MockCompose, slot string) {
	comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-"+slot).Return(0, nil)
	admin.EXPECT().ActiveConnections(gomock.Any(), "wt"+slot+"_local", "wt"+slot+"_test").Return(0, nil)
}

// leaseAt は、slot を owner が heartbeat の時刻でリースしている状態を作る。
func leaseAt(t *testing.T, dir, owner string, slot int, heartbeat time.Time) *Registry {
	t.Helper()
	r := NewRegistry(dir, owner, "b", 30*time.Minute, 8, func() time.Time { return heartbeat })
	acquireFresh(t, r, slot)
	require.NoError(t, r.WriteMeta(slot))

	return r
}

// blockScanLock は、.scan.lock を同名ディレクトリで塞ぎ、Lock を必ず失敗させる。
func blockScanLock(t *testing.T, r *Registry) {
	t.Helper()
	require.NoError(t, os.RemoveAll(filepath.Join(r.dir, ".scan.lock")))
	require.NoError(t, os.Mkdir(filepath.Join(r.dir, ".scan.lock"), dirPerm))
}

// requireScanLocked は、いま誰かが Lock を保持していることを確かめる。
func requireScanLocked(t *testing.T, r *Registry) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(r.dir, ".scan.lock"), os.O_RDWR, filePerm)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	require.ErrorIs(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// beforeLock は、番号を読んだ後、ロックを取る前のログ出力に合わせて change を呼びます。
func beforeLock(pool *Pool, change func()) {
	pool.logw = writerFunc(func(p []byte) (int, error) {
		change()

		return len(p), nil
	})
}

// requireScanUnlocked は、Lock が残っていないことを確かめます。
func requireScanUnlocked(t *testing.T, r *Registry) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(r.dir, ".scan.lock"), os.O_RDWR, filePerm)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
}

// waitForStopTimeout は、停止の上限に達するまで待ちます。上限が無くなっていても、試験は止まりません。
func waitForStopTimeout(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
}

// assertStopBounded は、停止を待つ上限が約 2 分であることを確かめます。
func assertStopBounded(ctx context.Context, t *testing.T) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	assert.True(t, ok)
	assert.InDelta(t, (2 * time.Minute).Seconds(), time.Until(deadline).Seconds(), 30)
}

// requireNotReclaimed は、番号が 1 つの台帳で、ほかの worktree が回収も DB の作成もできないことを確かめます。
func requireNotReclaimed(t *testing.T, reg *Registry) {
	t.Helper()
	other, admin, comp := newMockPool(t, "/w/other", "")
	comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
	other.reg = NewRegistry(reg.dir, "/w/other", "b", reg.ttl, 1, reg.now)
	expectRecorded(t, admin, other.reg)
	require.ErrorIs(t, other.Acquire(context.Background()), errNoFreeSlot)
}

func readSlotContent(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, slotFileName)) //nolint:gosec // テスト内の固定パス
	require.NoError(t, err)

	return string(b)
}

// expectRecorded は、reg がすでに記録されている PostgreSQL の応答を admin に登録します。
func expectRecorded(t *testing.T, admin *mock_dbslot.MockDBAdmin, reg *Registry) {
	t.Helper()

	dir, err := reg.Location()
	require.NoError(t, err)
	admin.EXPECT().RecordedRegistry(gomock.Any()).Return(dir, nil).AnyTimes()
}

// newAcquirePool は、この checkout の台帳がすでに記録されている newMockPool を返します。
func newAcquirePool(t *testing.T, root, appEnv string) (*Pool, *mock_dbslot.MockDBAdmin, *mock_dbslot.MockCompose) {
	t.Helper()

	pool, admin, comp := newMockPool(t, root, appEnv)
	expectRecorded(t, admin, pool.reg)

	return pool, admin, comp
}

func TestPool_Acquire(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空きスロット1を取得し DB 作成と .gobp-db-slot 書き出しを行う", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newAcquirePool(t, root, "")
			comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)
			expectIdle(admin, comp, "1")
			expectSlotDBs(admin, "1")

			require.NoError(t, pool.Acquire(context.Background()))

			content := readSlotContent(t, root)
			assert.Contains(t, content, "SLOT=1")
			assert.Contains(t, content, "DB_NAME_LOCAL=wt1_local")
			assert.Contains(t, content, "DB_NAME_TEST=wt1_test")
			assert.Contains(t, content, "API_HOST_PORT=8081")
			assert.Contains(t, content, "MOCK_AUTH_HOST_PORT=4001")
			assert.Contains(t, content, "DLV_HOST_PORT=2346")
			assert.Contains(t, content, "PPROF_HOST_PORT=6061")
			assert.Contains(t, content, "COMPOSE_PROJECT_NAME=gobp-shared")
			assert.Contains(t, content, "SERVE_PROJECT=gobp-wt-1")
		})

		t.Run("DB を用意する間は、そのスロットの生成もターゲットも始めさせず、終われば放す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newAcquirePool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)
			expectIdle(admin, comp, "1")
			admin.EXPECT().EnsureDatabase(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) error {
				requireLocked(t, pool.gen, "gen_schema_wt1")
				requireSlotInUse(t, pool.use, 1)

				return nil
			}).Times(2)
			admin.EXPECT().SetupDatabase(gomock.Any(), gomock.Any()).Return(nil).Times(2)

			require.NoError(t, pool.Acquire(context.Background()))

			holdLock(t, pool.gen, "gen_schema_wt1")
			requireSlotIdle(t, pool.use, 1)
		})

		t.Run("再取得は保持中のスロットを再利用する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newAcquirePool(t, root, "")
			comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil).Times(2)
			expectIdle(admin, comp, "1") // 記録の残る自分のスロットは、使用中かを確かめずに再利用する
			admin.EXPECT().EnsureDatabase(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			admin.EXPECT().SetupDatabase(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

			require.NoError(t, pool.Acquire(context.Background()))
			require.NoError(t, pool.Acquire(context.Background())) // reuse slot1

			assert.Contains(t, readSlotContent(t, root), "SLOT=1")
		})

		t.Run("DB を用意する間もロックを保持し、ほかの checkout に走査させない", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newAcquirePool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			expectIdle(admin, comp, "1")
			admin.EXPECT().EnsureDatabase(gomock.Any(), "wt1_local").DoAndReturn(func(context.Context, string) error {
				requireScanLocked(t, pool.reg)

				return errBoom
			})

			require.ErrorIs(t, pool.Acquire(context.Background()), errBoom)
		})

		t.Run("番号を読み取れないスロットファイルが残っていても、取り直して書き直す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newAcquirePool(t, root, "")
			writeSlot(t, root, "SLOT=abc\n")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			expectIdle(admin, comp, "1")
			expectSlotDBs(admin, "1")

			require.NoError(t, pool.Acquire(context.Background()))

			assert.Contains(t, readSlotContent(t, root), "SLOT=1\n")
		})

		t.Run("DB の用意に失敗してもリースを残し、再取得は小さい空きより先にそれを使う", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newAcquirePool(t, root, "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil).Times(2)
			expectIdle(admin, comp, "2")
			admin.EXPECT().EnsureDatabase(gomock.Any(), "wt2_local").Return(errBoom)
			require.ErrorIs(t, pool.Acquire(context.Background()), errBoom)
			require.True(t, pool.leasedToSelf(2))
			require.NoError(t, os.RemoveAll(pool.reg.lockDir(1)))
			expectIdle(admin, comp, "2")
			expectSlotDBs(admin, "2")

			require.NoError(t, pool.Acquire(context.Background()))

			assert.Contains(t, readSlotContent(t, root), "SLOT=2\n")
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("ロックを待つ間に他の worktree が取っていたら、再利用せず別の番号を取る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newAcquirePool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			expectIdle(admin, comp, "2")
			expectSlotDBs(admin, "2")
			// ロックを取る直前のログ出力に合わせて、持ち主を替える。以後のログでは何もしない。
			var once sync.Once
			var takeErr error
			pool.logw = writerFunc(func(p []byte) (int, error) {
				if bytes.Contains(p, []byte("leasing a slot")) {
					once.Do(func() {
						takeErr = NewRegistry(pool.reg.dir, "/w/other", "b", time.Hour, 12, pool.reg.now).WriteMeta(1)
					})
				}

				return len(p), nil
			})

			require.NoError(t, pool.Acquire(context.Background()))

			require.NoError(t, takeErr)
			m, _ := pool.reg.ReadMeta(1)
			assert.Equal(t, "/w/other", m.Owner)
			assert.Contains(t, readSlotContent(t, root), "SLOT=2\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳の記録は、台帳のロックを持ったまま確かめ、読めなければリースしない", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			admin.EXPECT().RecordedRegistry(gomock.Any()).DoAndReturn(func(context.Context) (string, error) {
				requireScanLocked(t, pool.reg)

				return "", errBoom
			})

			require.ErrorIs(t, pool.Acquire(context.Background()), errBoom)

			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("最初の記録も、台帳のロックを持ったまま行い、失敗すればリースしない", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			admin.EXPECT().RecordedRegistry(gomock.Any()).Return("", nil)
			admin.EXPECT().RecordRegistry(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) (string, error) {
				requireScanLocked(t, pool.reg)

				return "", errBoom
			})

			require.ErrorIs(t, pool.Acquire(context.Background()), errBoom)

			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("別の台帳が記録されていれば、空きが在っても、リースもせず DB にも触れずに断る", func(t *testing.T) {
			t.Parallel()

			// 空きの確認と DB の作成の期待を登録していないので、どちらかに進めば失敗する。
			pool, _, comp, _ := newRecordingPool(t, realTempDir(t), realTempDir(t))
			comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)

			require.ErrorIs(t, pool.Acquire(context.Background()), errOtherRegistry)

			assert.False(t, pool.reg.Exists(1))
			assert.NoFileExists(t, pool.slotFilePath())
			requireScanUnlocked(t, pool.reg)
		})

		t.Run("別の台帳が記録されていれば、保持中のスロットの DB も作り直さずに断る", func(t *testing.T) {
			t.Parallel()

			pool, _, comp, _ := newRecordingPool(t, realTempDir(t), realTempDir(t))
			leaseAt(t, pool.reg.dir, pool.cfg.Root, 1, time.Unix(1_000_000, 0))
			writeSlot(t, pool.cfg.Root, "SLOT=1\n")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			require.ErrorIs(t, pool.Acquire(context.Background()), errOtherRegistry)

			assert.True(t, pool.leasedToSelf(1))
		})

		t.Run("deploy 系 env（prd）では実行を拒否する", func(t *testing.T) {
			t.Parallel()

			// deploy 系は EnsureDir/UpSharedDB より前に弾かれるため mock 呼び出しは発生しない。
			pool, _, _ := newAcquirePool(t, t.TempDir(), config.EnvProduction)

			require.ErrorIs(t, pool.Acquire(context.Background()), errDeployEnvRefused)
		})

		t.Run("共有 DB 起動に失敗するとエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newAcquirePool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(errBoom)

			require.Error(t, pool.Acquire(context.Background()))
		})

		t.Run("DB 作成に失敗するとエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newAcquirePool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			expectIdle(admin, comp, "1")
			admin.EXPECT().EnsureDatabase(gomock.Any(), gomock.Any()).Return(errBoom)

			require.Error(t, pool.Acquire(context.Background()))
		})

		t.Run("DB セットアップに失敗するとエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newAcquirePool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			expectIdle(admin, comp, "1")
			admin.EXPECT().EnsureDatabase(gomock.Any(), "wt1_local").Return(nil)
			admin.EXPECT().SetupDatabase(gomock.Any(), "wt1_local").Return(errBoom)

			require.Error(t, pool.Acquire(context.Background()))
		})

		t.Run("全スロット使用中ならエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newAcquirePool(t, t.TempDir(), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			fillSlots(t, pool.reg.dir, pool.reg.MaxSlots())

			require.ErrorIs(t, pool.Acquire(context.Background()), errNoFreeSlot)
		})

		t.Run("再利用でもロックを取り、取れなければ DB にも meta にも触れずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newAcquirePool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			before, _ := pool.reg.ReadMeta(1)
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			blockScanLock(t, pool.reg)

			require.ErrorContains(t, pool.Acquire(context.Background()), "failed to open scan lock")

			after, _ := pool.reg.ReadMeta(1)
			assert.Equal(t, before, after)
		})
	})
}

func TestPool_leaseSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れの小さい番号があっても、空きを先に取り、期限切れの番号には問い合わせない", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1, 0))
			expectIdle(admin, comp, "2")

			lease, err := pool.leaseSlot(context.Background())

			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.hold.Close() })
			assert.Equal(t, 2, lease.slot)
			assert.Equal(t, "acquired", lease.verb)
			m, ok := pool.reg.ReadMeta(1)
			require.True(t, ok)
			assert.Equal(t, "/w/other", m.Owner)
		})

		t.Run("リースの無い番号でも app コンテナが稼働中なら飛ばす", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(1, nil)
			expectIdle(admin, comp, "2")

			lease, err := pool.leaseSlot(context.Background())

			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.hold.Close() })
			assert.Equal(t, 2, lease.slot)
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("空きが無ければ、使用中の期限切れを飛ばして、使われていない期限切れを回収する", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			leaseAt(t, pool.reg.dir, "/w/serving", 1, time.Unix(1, 0))
			leaseAt(t, pool.reg.dir, "/w/testing", 2, time.Unix(1, 0))
			leaseAt(t, pool.reg.dir, "/w/crashed", 3, time.Unix(1, 0))
			for slot := 4; slot <= pool.reg.MaxSlots(); slot++ {
				leaseAt(t, pool.reg.dir, "/w/active", slot, time.Unix(1_000_000, 0))
			}
			// 接続プールはアイドルで空になるため、接続を問い合わせる前に稼働中のコンテナだけで slot1 を守る。
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(2, nil)
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-2").Return(0, nil)
			admin.EXPECT().ActiveConnections(gomock.Any(), "wt2_local", "wt2_test").Return(1, nil)
			expectIdle(admin, comp, "3")

			lease, err := pool.leaseSlot(context.Background())

			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.hold.Close() })
			assert.Equal(t, 3, lease.slot)
			assert.Equal(t, "reclaimed stale", lease.verb)
			m, ok := pool.reg.ReadMeta(1)
			require.True(t, ok)
			assert.Equal(t, "/w/serving", m.Owner)
			m, ok = pool.reg.ReadMeta(2)
			require.True(t, ok)
			assert.Equal(t, "/w/testing", m.Owner)
			assert.True(t, pool.reg.Exists(3))
			assert.NoFileExists(t, pool.reg.metaPath(3))
		})

		t.Run("手元の記録が無くても、台帳に自分のリースがあれば、空きより先に再利用する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 3, time.Unix(1, 0))
			expectIdle(admin, comp, "3")

			lease, err := pool.leaseSlot(context.Background())

			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.hold.Close() })
			assert.Equal(t, 3, lease.slot)
			assert.Equal(t, "reuse", lease.verb)
		})

		t.Run("保持者を読み取れない番号は、回収せず次を取る", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			breakMeta(t, pool.reg, 1)
			expectIdle(admin, comp, "2")

			lease, err := pool.leaseSlot(context.Background())

			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.hold.Close() })
			assert.Equal(t, 2, lease.slot)
			assert.DirExists(t, pool.reg.metaPath(1))
		})

		t.Run("記録した番号が他の worktree に回収されていれば、再利用せず別の番号を取る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=1\n")
			expectIdle(admin, comp, "2")

			lease, err := pool.leaseSlot(context.Background())

			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.hold.Close() })
			assert.Equal(t, 2, lease.slot)
			assert.Equal(t, "acquired", lease.verb)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録した自分のスロットで生成が動いていれば、別の番号を取らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 3, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=3\n")
			holdLock(t, pool.gen, "gen_schema_wt3")

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errSchemaGenRunning)
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("記録した自分のスロットをターゲットが使っていれば、別の番号を取らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 3, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=3\n")
			useSlot(t, pool.use, 3)

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errSlotInUse)
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("記録の無い自分のスロットで生成が動いていれば、別の番号を取らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 3, time.Unix(1_000_000, 0))
			expectIdle(admin, comp, "3")
			holdLock(t, pool.gen, "gen_schema_wt3")

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errSchemaGenRunning)
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("取れる番号が無ければ errNoFreeSlot を返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			fillSlots(t, pool.reg.dir, pool.reg.MaxSlots())

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errNoFreeSlot)
		})

		t.Run("使用中かを確かめられなければ、取らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, errBoom)

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errBoom)
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("空きのロックを作れなければ、期限切れの回収へ進まずエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			leaseAt(t, pool.reg.dir, "/w/other", 2, time.Unix(1, 0))
			// 使われていないと答えた直後に台帳を失わせ、1 番のロックの作成だけを失敗させる。
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)
			admin.EXPECT().ActiveConnections(gomock.Any(), "wt1_local", "wt1_test").
				DoAndReturn(func(context.Context, ...string) (int, error) { return 0, os.RemoveAll(pool.reg.dir) })

			_, err := pool.leaseSlot(context.Background())

			require.ErrorContains(t, err, "failed to create slot lock")
		})

		t.Run("空きが無いときも、保持者を読み取れない番号は回収せず、読み取れなかったことをエラーに添える", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			fillSlots(t, pool.reg.dir, pool.reg.MaxSlots())
			breakMeta(t, pool.reg, 1)

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errNoFreeSlot)
			assert.DirExists(t, pool.reg.metaPath(1))
			require.ErrorContains(t, err, "cannot tell who holds slot 1")
		})

		t.Run("記録の無い自分のリースが使用中なら、別の番号を取らずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 3, time.Unix(1, 0))
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-3").Return(1, nil)

			_, err := pool.leaseSlot(context.Background())

			require.ErrorIs(t, err, errOwnLeaseInUse)
			assert.False(t, pool.reg.Exists(1))
		})
	})
}

func TestPool_unrecordedLease(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳にある自分のリースの番号を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1, 0))
			leaseAt(t, pool.reg.dir, root, 2, time.Unix(1, 0))
			expectIdle(admin, comp, "2")

			slot, ok, err := pool.unrecordedLease(context.Background())

			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, 2, slot)
		})

		t.Run("自分のリースが無ければ false を返し、使用中かも問い合わせない", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1, 0))

			_, ok, err := pool.unrecordedLease(context.Background())

			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使用中なら、番号と止め方を添えたエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 2, time.Unix(1, 0))
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-2").Return(1, nil)

			_, _, err := pool.unrecordedLease(context.Background())

			require.ErrorIs(t, err, errOwnLeaseInUse)
			require.ErrorContains(t, err, "COMPOSE_PROJECT_NAME=gobp-wt-2 docker compose")
			require.ErrorContains(t, err, "rebuilds its databases")
		})

		t.Run("使用中かを確かめられなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 2, time.Unix(1, 0))
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-2").Return(0, errBoom)

			_, _, err := pool.unrecordedLease(context.Background())

			require.ErrorIs(t, err, errBoom)
		})
	})
}

func TestPool_noFreeSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持者を読み取れない番号だけを、原因と一緒に添える", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1, 0))
			breakMeta(t, pool.reg, 2)

			err := pool.noFreeSlot()

			require.ErrorIs(t, err, errNoFreeSlot)
			require.ErrorContains(t, err, "cannot tell who holds slot 2")
			assert.NotContains(t, err.Error(), "slot 1")
		})
	})
}

func TestPool_takeIdle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象で、使われていなければ取る", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			expectIdle(admin, comp, "2")

			_, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{
				want: func(int) bool { return true }, take: pool.reg.TryAcquireFresh,
			})

			require.NoError(t, err)
			assert.True(t, taken)
			assert.True(t, pool.reg.Exists(2))
		})

		t.Run("対象でなければ、使用中かも問い合わせない", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")

			_, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{
				want: func(int) bool { return false }, take: pool.reg.TryAcquireFresh,
			})

			require.NoError(t, err)
			assert.False(t, taken)
		})

		t.Run("取ったスロットの 2 つのロックを、呼び出し側へ渡す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			expectIdle(admin, comp, "2")

			hold, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{
				want: func(int) bool { return true }, take: pool.reg.TryAcquireFresh,
			})

			require.NoError(t, err)
			require.True(t, taken)
			requireLocked(t, pool.gen, "gen_schema_wt2")
			requireSlotInUse(t, pool.use, 2)
			require.NoError(t, hold.Close())
		})

		t.Run("期限切れでも、ターゲットが使っていれば、使用中かも問い合わせずに飛ばす", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			leaseAt(t, pool.reg.dir, "/w/other", 2, time.Unix(1, 0))
			useSlot(t, pool.use, 2)

			_, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{want: pool.reg.IsStale, take: pool.reg.TryReclaim})

			require.NoError(t, err)
			assert.False(t, taken)
			m, ok := pool.reg.ReadMeta(2)
			require.True(t, ok)
			assert.Equal(t, "/w/other", m.Owner)
		})

		t.Run("生成が動いていれば、使用中かも問い合わせずに飛ばす", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			holdLock(t, pool.gen, "gen_schema_wt2")

			_, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{
				want: func(int) bool { return true }, take: pool.reg.TryAcquireFresh,
			})

			require.NoError(t, err)
			assert.False(t, taken)
			assert.False(t, pool.reg.Exists(2))
		})

		t.Run("使用中で取らなければ、2 つのロックを残さない", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-2").Return(1, nil)

			_, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{
				want: func(int) bool { return true }, take: pool.reg.TryAcquireFresh,
			})

			require.NoError(t, err)
			assert.False(t, taken)
			holdLock(t, pool.gen, "gen_schema_wt2")
			requireSlotIdle(t, pool.use, 2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを確かめられなければ、取らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			require.NoError(t, os.Mkdir(filepath.Join(pool.gen.dir, "gen_schema_wt2.lock"), dirPerm))

			_, taken, err := pool.takeIdle(context.Background(), 2, leaseStep{
				want: func(int) bool { return true }, take: pool.reg.TryAcquireFresh,
			})

			require.ErrorContains(t, err, "failed to open the schema-generation lock")
			assert.False(t, taken)
			assert.False(t, pool.reg.Exists(2))
		})
	})
}

func TestPool_takeUnused(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続が残っていれば取らない", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-2").Return(0, nil)
			admin.EXPECT().ActiveConnections(gomock.Any(), "wt2_local", "wt2_test").Return(1, nil)

			taken, err := pool.takeUnused(context.Background(), 2, leaseStep{take: pool.reg.TryAcquireFresh})

			require.NoError(t, err)
			assert.False(t, taken)
			assert.False(t, pool.reg.Exists(2))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使用中かを確かめられなければ、取らずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-2").Return(0, errBoom)

			_, err := pool.takeUnused(context.Background(), 2, leaseStep{take: pool.reg.TryAcquireFresh})

			require.ErrorIs(t, err, errBoom)
			assert.False(t, pool.reg.Exists(2))
		})
	})
}

func TestPool_reuseSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つのロックを持って返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")

			lease, err := pool.reuseSlot(3)

			require.NoError(t, err)
			assert.Equal(t, 3, lease.slot)
			assert.Equal(t, "reuse", lease.verb)
			requireLocked(t, pool.gen, "gen_schema_wt3")
			requireSlotInUse(t, pool.use, 3)
			require.NoError(t, lease.hold.Close())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成が動いていればエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			holdLock(t, pool.gen, "gen_schema_wt3")

			_, err := pool.reuseSlot(3)

			require.ErrorIs(t, err, errSchemaGenRunning)
		})
	})
}

func TestPool_holdSlot(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成が動いていれば、待たずに番号を添えてエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			holdLock(t, pool.gen, "gen_schema_wt3")

			_, err := pool.holdSlot(3)

			require.ErrorIs(t, err, errSchemaGenRunning)
			require.ErrorContains(t, err, "slot 3")
		})

		t.Run("ターゲットが使っていれば、番号を添えてエラーを返し、生成のロックを残さない", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			useSlot(t, pool.use, 3)

			_, err := pool.holdSlot(3)

			require.ErrorIs(t, err, errSlotInUse)
			require.ErrorContains(t, err, "slot 3")
			holdLock(t, pool.gen, "gen_schema_wt3")
		})

		t.Run("使用中のロックを確かめられなければ、使用中とはみなさずエラーを返し、生成のロックを残さない", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			require.NoError(t, os.Mkdir(filepath.Join(pool.use.dir, "wt3.lock"), dirPerm))

			_, err := pool.holdSlot(3)

			require.ErrorContains(t, err, "failed to open the slot-use lock")
			require.NotErrorIs(t, err, errSlotInUse)
			holdLock(t, pool.gen, "gen_schema_wt3")
		})

		t.Run("ロックを確かめられなければ、生成中とはみなさずエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			require.NoError(t, os.Mkdir(filepath.Join(pool.gen.dir, "gen_schema_wt3.lock"), dirPerm))

			_, err := pool.holdSlot(3)

			require.ErrorContains(t, err, "failed to open the schema-generation lock")
			require.NotErrorIs(t, err, errSchemaGenRunning)
		})
	})
}

func Test_slotHold_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方のロックを放す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			hold, err := pool.holdSlot(3)
			require.NoError(t, err)

			require.NoError(t, hold.Close())

			holdLock(t, pool.gen, "gen_schema_wt3")
			requireSlotIdle(t, pool.use, 3)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片方を閉じられなくても、もう片方は放し、エラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			hold, err := pool.holdSlot(3)
			require.NoError(t, err)
			require.NoError(t, hold.use.Close())

			require.ErrorIs(t, hold.Close(), os.ErrClosed)

			holdLock(t, pool.gen, "gen_schema_wt3")
		})
	})
}

func TestPool_leasedToSelf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自分のリースだけを true とする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			leaseAt(t, pool.reg.dir, "/w/other", 2, time.Unix(1, 0))

			assert.True(t, pool.leasedToSelf(1))
			assert.False(t, pool.leasedToSelf(2))
		})

		t.Run("保持者を読み取れなければ false とする", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			breakMeta(t, pool.reg, 1)

			assert.False(t, pool.leasedToSelf(1))
		})
	})
}

func TestPool_slotInUse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("app コンテナが稼働していれば使用中と判定する", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(1, nil)

			busy, err := pool.slotInUse(context.Background(), 1)

			require.NoError(t, err)
			assert.True(t, busy)
		})

		t.Run("コンテナが無くても DB 接続があれば使用中と判定する", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)
			admin.EXPECT().ActiveConnections(gomock.Any(), "wt1_local", "wt1_test").Return(2, nil)

			busy, err := pool.slotInUse(context.Background(), 1)

			require.NoError(t, err)
			assert.True(t, busy)
		})

		t.Run("コンテナも DB 接続も無ければ未使用と判定する", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)
			admin.EXPECT().ActiveConnections(gomock.Any(), "wt1_local", "wt1_test").Return(0, nil)

			busy, err := pool.slotInUse(context.Background(), 1)

			require.NoError(t, err)
			assert.False(t, busy)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コンテナ確認が失敗すればエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, errBoom)

			_, err := pool.slotInUse(context.Background(), 1)

			require.ErrorIs(t, err, errBoom)
		})

		t.Run("接続確認が失敗すればエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)
			admin.EXPECT().ActiveConnections(gomock.Any(), "wt1_local", "wt1_test").Return(0, errBoom)

			_, err := pool.slotInUse(context.Background(), 1)

			require.ErrorIs(t, err, errBoom)
		})
	})
}

func TestPool_Release(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得したスロットの serve コンテナを停止し、リースと .gobp-db-slot を消す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, admin, comp := newAcquirePool(t, root, "")
			comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)
			expectIdle(admin, comp, "1")
			expectSlotDBs(admin, "1")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)

			require.NoError(t, pool.Acquire(context.Background()))
			require.NoError(t, pool.Release(context.Background(), false))

			assert.NoFileExists(t, pool.slotFilePath())
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("イメージの削除を求められたら、停止と一緒に消す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", true).Return(nil)

			require.NoError(t, pool.Release(context.Background(), true))

			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("イメージの削除を求められても、他の worktree のスロットでは docker に触れない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=1\n")

			require.NoError(t, pool.Release(context.Background(), true))

			assert.True(t, pool.reg.Exists(1))
			assert.NoFileExists(t, pool.slotFilePath())
		})

		t.Run("イメージの削除を求められても、記録の無いスロットでは稼働を確かめるだけにする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)

			require.NoError(t, pool.Release(context.Background(), true))
		})

		t.Run("スロット未保持なら何もしない", func(t *testing.T) {
			t.Parallel()

			pool, _, logbuf := newMockPoolWithLog(t, t.TempDir(), t.TempDir())

			require.NoError(t, pool.Release(context.Background(), false))

			assert.Contains(t, logbuf.String(), "no slot held by this worktree")
		})

		t.Run("台帳のディレクトリが無くても、残った .gobp-db-slot を片付ける", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, comp, _ := newMockPoolWithLog(t, root, filepath.Join(t.TempDir(), "missing"))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)

			require.NoError(t, pool.Release(context.Background(), false))

			assert.NoFileExists(t, pool.slotFilePath())
		})

		t.Run("停止の間もロックを保持し、ほかの checkout に走査させない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).DoAndReturn(func(context.Context, string, bool) error {
				requireScanLocked(t, pool.reg)

				return nil
			})

			require.NoError(t, pool.Release(context.Background(), false))
		})

		t.Run("停止に失敗した後の再実行は、停止からやり直して解放する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(errBoom)
			require.ErrorIs(t, pool.Release(context.Background(), false), errBoom)
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)

			require.NoError(t, pool.Release(context.Background(), false))

			assert.False(t, pool.reg.Exists(1))
			assert.NoFileExists(t, pool.slotFilePath())
		})

		t.Run("リースだけを解放した後に他の worktree が取っても、再実行は相手のコンテナとリースに触れない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).DoAndReturn(func(context.Context, string, bool) error {
				// 停止の間にファイルをディレクトリへ替え、リースの解放の後の削除だけを失敗させる。
				return xerrors.Join(os.Remove(pool.slotFilePath()), os.MkdirAll(filepath.Join(pool.slotFilePath(), "child"), dirPerm))
			})
			require.ErrorContains(t, pool.Release(context.Background(), false), "failed to delete .gobp-db-slot")
			require.NoError(t, os.RemoveAll(pool.slotFilePath()))
			writeSlot(t, root, "SLOT=1\n")
			other := leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1, 0))

			require.NoError(t, pool.Release(context.Background(), false))

			owned, err := other.OwnedBySelf(1)
			require.NoError(t, err)
			assert.True(t, owned)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを取れなければ、停止も削除もせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			blockScanLock(t, pool.reg)

			require.ErrorContains(t, pool.Release(context.Background(), false), "failed to open scan lock")

			assert.FileExists(t, pool.slotFilePath())
			assert.True(t, pool.leasedToSelf(1))
		})

		t.Run(".gobp-db-slot の番号が壊れていれば、ファイルを残してエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=abc\n")

			require.ErrorIs(t, pool.Release(context.Background(), false), errSlotFileBroken)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("停止を打ち切っても、ロックを放し、期限切れだったスロットを他の worktree に回収させない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			pool.stopTimeout = time.Millisecond
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", true).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				waitForStopTimeout(ctx)
				// 停止の前に延ばした期限は、待つ間に切れる。
				pool.reg.now = func() time.Time { return time.Unix(1_000_000, 0).Add(2 * pool.reg.ttl) }

				return errBoom
			})

			require.ErrorIs(t, pool.Release(context.Background(), true), errStopTimeout)

			requireScanUnlocked(t, pool.reg)
			requireNotReclaimed(t, pool.reg)
			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("ロックを待つ間に別の番号へ取り直されたら、新しいリースを解放せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			leaseAt(t, pool.reg.dir, root, 2, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			beforeLock(pool, func() { writeSlot(t, root, "SLOT=2\n") })

			require.ErrorIs(t, pool.Release(context.Background(), false), errSlotChanged)

			assert.True(t, pool.leasedToSelf(1))
			assert.True(t, pool.leasedToSelf(2))
		})
	})
}

func TestPool_Stop(t *testing.T) {
	t.Parallel()

	leased := Values{SlotHeld: true, AppProject: "gobp-wt-1"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持するスロットの app を、ロックの中で停止し、リースは残す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				requireScanLocked(t, pool.reg)
				assertStopBounded(ctx, t)
				m, ok := pool.reg.ReadMeta(1)
				assert.True(t, ok)
				assert.Equal(t, time.Unix(1_000_000, 0).UTC(), m.Heartbeat.UTC())

				return nil
			})

			require.NoError(t, pool.Stop(context.Background(), leased))

			requireScanUnlocked(t, pool.reg)
			assert.True(t, pool.leasedToSelf(1))
			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("スロットの無い主 checkout は、自分のプロジェクトを停止する", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-app-x", false).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				assertStopBounded(ctx, t)

				return nil
			})

			require.NoError(t, pool.Stop(context.Background(), Values{AppProject: "gobp-app-x"}))
		})

		t.Run("プロジェクトを所有しない worktree は、何も停止しない", func(t *testing.T) {
			t.Parallel()

			pool, _, logbuf := newMockPoolWithLog(t, t.TempDir(), t.TempDir())

			require.NoError(t, pool.Stop(context.Background(), Values{}))

			assert.Contains(t, logbuf.String(), "nothing to stop")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを待つ間に他の worktree が取ったスロットの app は、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			beforeLock(pool, func() {
				_, err := pool.reg.Release(1)
				require.NoError(t, err)
				leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			})

			require.ErrorIs(t, pool.Stop(context.Background(), leased), errSlotChanged)
		})

		t.Run("ロックを待つ間に解放されていれば、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			beforeLock(pool, func() {
				_, err := pool.reg.Release(1)
				require.NoError(t, err)
				require.NoError(t, os.Remove(pool.slotFilePath()))
			})

			require.ErrorIs(t, pool.Stop(context.Background(), leased), errSlotChanged)
		})

		t.Run("ロックを待つ間に別の番号へ取り直されていれば、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			beforeLock(pool, func() {
				leaseAt(t, pool.reg.dir, root, 2, time.Unix(1, 0))
				writeSlot(t, root, "SLOT=2\n")
			})

			require.ErrorIs(t, pool.Stop(context.Background(), leased), errSlotChanged)
		})

		t.Run("停止を打ち切っても、ロックを放し、期限切れだったスロットを他の worktree に回収させない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			pool.stopTimeout = time.Millisecond
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				waitForStopTimeout(ctx)
				// 停止の前に延ばした期限は、待つ間に切れる。
				pool.reg.now = func() time.Time { return time.Unix(1_000_000, 0).Add(2 * pool.reg.ttl) }

				return errBoom
			})

			require.ErrorIs(t, pool.Stop(context.Background(), leased), errStopTimeout)

			requireScanUnlocked(t, pool.reg)
			requireNotReclaimed(t, pool.reg)
		})

		t.Run("保持者を読み取れなければ、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			breakMeta(t, pool.reg, 1)
			writeSlot(t, root, "SLOT=1\n")

			require.ErrorContains(t, pool.Stop(context.Background(), leased), "cannot tell who holds slot 1")
		})

		t.Run(".gobp-db-slot の番号が壊れていれば、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=abc\n")

			require.ErrorIs(t, pool.Stop(context.Background(), leased), errSlotFileBroken)
		})

		t.Run("ロックを取れなければ、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			blockScanLock(t, pool.reg)

			require.ErrorContains(t, pool.Stop(context.Background(), leased), "failed to open scan lock")
		})

		t.Run("台帳のディレクトリが symlink なら、停止せずエラーを返す", func(t *testing.T) {
			t.Parallel()

			link := filepath.Join(t.TempDir(), "pool")
			require.NoError(t, os.Symlink(t.TempDir(), link))
			pool, _, _ := newMockPoolWithLog(t, t.TempDir(), link)

			require.ErrorIs(t, pool.Stop(context.Background(), leased), errPoolDirSymlink)
		})
	})
}

func TestPool_stopLeased(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止を始める前に、リースの期限を延ばす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", true).DoAndReturn(func(context.Context, string, bool) error {
				m, ok := pool.reg.ReadMeta(1)
				require.True(t, ok)
				assert.Equal(t, time.Unix(1_000_000, 0).UTC(), m.Heartbeat.UTC())

				return nil
			})

			require.NoError(t, pool.stopLeased(context.Background(), 1, true))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限を延ばせなければ、停止を始めない", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")

			require.ErrorIs(t, pool.stopLeased(context.Background(), 1, false), fs.ErrNotExist)
		})

		t.Run("停止に失敗したら、停止に掛かった分だけ減った期限を延ばし直す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).DoAndReturn(func(context.Context, string, bool) error {
				pool.reg.now = func() time.Time { return time.Unix(1_000_120, 0) }

				return errBoom
			})

			require.ErrorIs(t, pool.stopLeased(context.Background(), 1, false), errBoom)

			m, ok := pool.reg.ReadMeta(1)
			require.True(t, ok)
			assert.Equal(t, time.Unix(1_000_120, 0).UTC(), m.Heartbeat.UTC())
		})
	})
}

func TestPool_stopApp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限を付けて、指定のプロジェクトを停止する", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-app-x", true).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				assertStopBounded(ctx, t)

				return nil
			})

			require.NoError(t, pool.stopApp(context.Background(), "gobp-app-x", true))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限に達したら、停止の失敗とは別のエラーと元の原因を返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			pool.stopTimeout = time.Millisecond
			comp.EXPECT().DownServe(gomock.Any(), "gobp-app-x", false).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				waitForStopTimeout(ctx)

				return errBoom
			})

			err := pool.stopApp(context.Background(), "gobp-app-x", false)
			require.ErrorIs(t, err, errStopTimeout)
			require.ErrorContains(t, err, "boom")
		})

		t.Run("上限の前の失敗は、そのまま返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-app-x", false).Return(errBoom)

			err := pool.stopApp(context.Background(), "gobp-app-x", false)
			require.ErrorIs(t, err, errBoom)
			require.NotErrorIs(t, err, errStopTimeout)
		})
	})
}

func TestPool_releaseRecorded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リースを他 worktree に回収されていれば compose を触らず slot ファイルだけ捨てる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, logbuf := newMockPoolWithLog(t, root, t.TempDir())
			other := leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=1\n")

			require.NoError(t, pool.releaseRecorded(context.Background(), 1, false))

			owned, err := other.OwnedBySelf(1)
			require.NoError(t, err)
			assert.True(t, owned, "現保持者のリースを奪ってはならない")
			assert.NoFileExists(t, pool.slotFilePath())
			assert.Contains(t, logbuf.String(), "slot 1 is held by another worktree")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを待つ間に別の番号へ取り直されていれば、どちらのスロットにも触れない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 2, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=2\n")

			require.ErrorIs(t, pool.releaseRecorded(context.Background(), 1, false), errSlotChanged)

			assert.FileExists(t, pool.slotFilePath())
			assert.True(t, pool.leasedToSelf(2))
		})

		t.Run("ほかの worktree のリースでも、そのスロットで生成が動いていれば、slot ファイルを残して断る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=1\n")
			holdLock(t, pool.gen, "gen_schema_wt1")

			require.ErrorIs(t, pool.releaseRecorded(context.Background(), 1, false), errSchemaGenRunning)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("ほかの worktree のリースでも、そのスロットをターゲットが使っていれば、slot ファイルを残して断る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, "/w/other", 1, time.Unix(1_000_000, 0))
			writeSlot(t, root, "SLOT=1\n")
			useSlot(t, pool.use, 1)

			require.ErrorIs(t, pool.releaseRecorded(context.Background(), 1, false), errSlotInUse)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("保持者を読み取れなければ、停止も削除もせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			breakMeta(t, pool.reg, 1)
			writeSlot(t, root, "SLOT=1\n")

			require.ErrorContains(t, pool.releaseRecorded(context.Background(), 1, false), "cannot tell who holds slot 1")

			assert.FileExists(t, pool.slotFilePath())
			assert.True(t, pool.reg.Exists(1))
		})

		t.Run("ロックを待つ間に .gobp-db-slot が消えていれば、リースに触れない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))

			require.ErrorIs(t, pool.releaseRecorded(context.Background(), 1, false), errSlotChanged)

			assert.True(t, pool.leasedToSelf(1))
		})

		t.Run(".gobp-db-slot を読み直せなければ、リースに触れずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			require.NoError(t, os.Mkdir(pool.slotFilePath(), dirPerm))

			require.ErrorContains(t, pool.releaseRecorded(context.Background(), 1, false), "failed to read .gobp-db-slot")

			assert.True(t, pool.leasedToSelf(1))
		})
	})
}

func TestPool_releaseOwned(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて済んだときだけ released と記録する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, comp, logbuf := newMockPoolWithLog(t, root, t.TempDir())
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)

			require.NoError(t, pool.releaseOwned(context.Background(), 1, false))

			assert.False(t, pool.reg.Exists(1))
			assert.NoFileExists(t, pool.slotFilePath())
			assert.Contains(t, logbuf.String(), "released slot 1")
		})

		t.Run("リースを消し終わるまで、次の生成もターゲットも始めさせない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, comp, _ := newMockPoolWithLog(t, root, t.TempDir())
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)
			released := false
			pool.logw = writerFunc(func(p []byte) (int, error) {
				released = true
				assert.False(t, pool.reg.Exists(1))
				requireLocked(t, pool.gen, "gen_schema_wt1")
				requireSlotInUse(t, pool.use, 1)

				return len(p), nil
			})

			require.NoError(t, pool.releaseOwned(context.Background(), 1, false))

			assert.True(t, released)
			holdLock(t, pool.gen, "gen_schema_wt1")
			requireSlotIdle(t, pool.use, 1)
		})

		t.Run("退避したリースを消し残しても、場所をログに出して解放を終える", func(t *testing.T) {
			t.Parallel()

			skipIfRoot(t)
			root := t.TempDir()
			pool, comp, logbuf := newMockPoolWithLog(t, root, t.TempDir())
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			lockUndeletable(t, pool.reg, 1)
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)

			require.NoError(t, pool.releaseOwned(context.Background(), 1, false))

			assert.NoFileExists(t, pool.slotFilePath())
			assert.Contains(t, logbuf.String(), "could not be deleted")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成が動いていれば、何も止めず、リースと .gobp-db-slot を残してエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			holdLock(t, pool.gen, "gen_schema_wt1")

			require.ErrorIs(t, pool.releaseOwned(context.Background(), 1, false), errSchemaGenRunning)

			assert.True(t, pool.leasedToSelf(1))
			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("ターゲットが使っていれば、何も止めず、リースと .gobp-db-slot を残し、終わればやり直せる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			target := useSlot(t, pool.use, 1)

			require.ErrorIs(t, pool.releaseOwned(context.Background(), 1, false), errSlotInUse)

			assert.True(t, pool.leasedToSelf(1))
			assert.FileExists(t, pool.slotFilePath())

			require.NoError(t, target.Close())
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)
			require.NoError(t, pool.releaseOwned(context.Background(), 1, false))
			assert.False(t, pool.reg.Exists(1))
		})

		t.Run("停止に失敗したら、リースと .gobp-db-slot を残してエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, comp, logbuf := newMockPoolWithLog(t, root, t.TempDir())
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(errBoom)

			require.ErrorIs(t, pool.releaseOwned(context.Background(), 1, false), errBoom)

			assert.True(t, pool.leasedToSelf(1))
			assert.FileExists(t, pool.slotFilePath())
			assert.NotContains(t, logbuf.String(), "released slot")
		})

		t.Run("リースのロックが見つからなければ、停止せず、.gobp-db-slot を残してエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")

			require.ErrorIs(t, pool.releaseOwned(context.Background(), 1, false), fs.ErrNotExist)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run(".gobp-db-slot を消せなければ、リースの解放後でもエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, comp, logbuf := newMockPoolWithLog(t, root, t.TempDir())
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			require.NoError(t, os.MkdirAll(filepath.Join(pool.slotFilePath(), "child"), dirPerm))
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)

			require.ErrorContains(t, pool.releaseOwned(context.Background(), 1, false), "failed to delete .gobp-db-slot")

			assert.False(t, pool.reg.Exists(1))
			assert.NotContains(t, logbuf.String(), "released slot")
		})

		t.Run("停止が上限に達したら、リースと .gobp-db-slot を残してエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			pool.stopTimeout = time.Millisecond
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).DoAndReturn(func(ctx context.Context, _ string, _ bool) error {
				waitForStopTimeout(ctx)

				return errBoom
			})

			require.ErrorIs(t, pool.releaseOwned(context.Background(), 1, false), errStopTimeout)

			assert.True(t, pool.leasedToSelf(1))
			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("リースのロックを動かせなければ、リースも .gobp-db-slot も残し、解放したと言わない", func(t *testing.T) {
			t.Parallel()

			skipIfRoot(t)
			root := t.TempDir()
			pool, comp, logbuf := newMockPoolWithLog(t, root, t.TempDir())
			leaseAt(t, pool.reg.dir, root, 1, time.Unix(1, 0))
			writeSlot(t, root, "SLOT=1\n")
			freezeDir(t, pool.reg.dir)
			comp.EXPECT().DownServe(gomock.Any(), "gobp-wt-1", false).Return(nil)

			require.ErrorContains(t, pool.releaseOwned(context.Background(), 1, false), "failed to remove slot lock")

			assert.True(t, pool.leasedToSelf(1))
			assert.FileExists(t, pool.slotFilePath())
			assert.NotContains(t, logbuf.String(), "released")
		})
	})
}

func TestPool_releaseUnrecorded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("app が動いていなければ、停止もリースの削除もせず .gobp-db-slot だけを消す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			acquireFresh(t, pool.reg, 1)
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)

			require.NoError(t, pool.releaseUnrecorded(context.Background(), 1))

			assert.NoFileExists(t, pool.slotFilePath())
			assert.True(t, pool.reg.Exists(1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("app が動いていれば、停止せずファイルを残し、止め方を添えたエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(1, nil)

			err := pool.releaseUnrecorded(context.Background(), 1)

			require.ErrorIs(t, err, errUnleasedServeRunning)
			require.ErrorContains(t, err, "COMPOSE_PROJECT_NAME=gobp-wt-1 docker compose")
			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("そのスロットで生成が動いていれば、ファイルを残して断る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")
			holdLock(t, pool.gen, "gen_schema_wt1")

			require.ErrorIs(t, pool.releaseUnrecorded(context.Background(), 1), errSchemaGenRunning)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("そのスロットをターゲットが使っていれば、ファイルを残して断る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")
			useSlot(t, pool.use, 1)

			require.ErrorIs(t, pool.releaseUnrecorded(context.Background(), 1), errSlotInUse)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run("app が動いているかを確かめられなければ、ファイルを残してエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, comp := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, errBoom)

			require.ErrorIs(t, pool.releaseUnrecorded(context.Background(), 1), errBoom)

			assert.FileExists(t, pool.slotFilePath())
		})

		t.Run(".gobp-db-slot を消せなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp := newMockPool(t, t.TempDir(), "")
			require.NoError(t, os.MkdirAll(filepath.Join(pool.slotFilePath(), "child"), dirPerm))
			comp.EXPECT().RunningContainers(gomock.Any(), "gobp-wt-1").Return(0, nil)

			require.ErrorContains(t, pool.releaseUnrecorded(context.Background(), 1), "failed to delete .gobp-db-slot")
		})
	})
}

func TestPool_removeSlotFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルを消し、既に無くてもエラーにしない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			pool, _, _ := newMockPool(t, root, "")
			writeSlot(t, root, "SLOT=1\n")

			require.NoError(t, pool.removeSlotFile())
			assert.NoFileExists(t, pool.slotFilePath())
			require.NoError(t, pool.removeSlotFile())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消せなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, t.TempDir(), "")
			require.NoError(t, os.MkdirAll(filepath.Join(pool.slotFilePath(), "child"), dirPerm))

			require.ErrorContains(t, pool.removeSlotFile(), "failed to delete .gobp-db-slot")
		})
	})
}

func TestPool_slotFileHasNoTrailingSpace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pool, admin, comp := newAcquirePool(t, root, "")
	comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)
	expectIdle(admin, comp, "1")
	expectSlotDBs(admin, "1")
	require.NoError(t, pool.Acquire(context.Background()))

	b, err := os.ReadFile(filepath.Join(root, ".gobp-db-slot")) //nolint:gosec // テスト内の固定パス
	require.NoError(t, err)
	for line := range strings.SplitSeq(strings.TrimRight(string(b), "\n"), "\n") {
		assert.Equal(t, line, strings.TrimSpace(line), "行に余分な空白がないこと")
	}
}

func TestNewPool(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した依存・設定・2 つの出力先をそのまま保持した Pool を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			admin := mock_dbslot.NewMockDBAdmin(ctrl)
			comp := mock_dbslot.NewMockCompose(ctrl)
			reg := NewRegistry(t.TempDir(), "/w/self", "branch", 30*time.Minute, 8,
				func() time.Time { return time.Unix(1_000_000, 0) })
			cfg := Config{Root: "/w/self", SharedProject: "gobp-shared", APIBasePort: 8080}
			var out, logw bytes.Buffer

			locks, use := NewSchemaGenLocks(t.TempDir()), NewSlotUseLocks(t.TempDir())
			pool := NewPool(reg, PoolLocks{SchemaGen: locks, SlotUse: use}, admin, comp, cfg, &out, &logw)

			assert.Equal(t, &Pool{
				reg: reg, gen: locks, use: use, admin: admin, comp: comp, cfg: cfg, out: &out, logw: &logw, stopTimeout: 2 * time.Minute,
			}, pool)
		})
	})
}

func TestPool_logf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("[db-slot] 接頭辞付きの 1 行を標準出力ではなく進捗ログへ書く", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			reg := NewRegistry(t.TempDir(), "/w/self", "branch", 30*time.Minute, 8,
				func() time.Time { return time.Unix(1_000_000, 0) })
			var out, logw bytes.Buffer
			pool := NewPool(
				reg,
				PoolLocks{SchemaGen: NewSchemaGenLocks(t.TempDir()), SlotUse: NewSlotUseLocks(t.TempDir())},
				mock_dbslot.NewMockDBAdmin(ctrl),
				mock_dbslot.NewMockCompose(ctrl),
				Config{Root: "/w/self"},
				&out,
				&logw,
			)

			pool.logf("reclaim stale slot %d", 3)

			assert.Equal(t, "[db-slot] reclaim stale slot 3\n", logw.String())
			assert.Empty(t, out.String())
		})
	})
}

func TestPool_slotFilePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自 worktree ルート直下の .gobp-db-slot を指す", func(t *testing.T) {
			t.Parallel()

			pool, _, _ := newMockPool(t, "/w/self", "")

			assert.Equal(t, "/w/self/.gobp-db-slot", pool.slotFilePath())
		})
	})
}

func Test_dbLocal(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット番号から local データベース名を組み立てる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "wt3_local", dbLocal(3))
		})
	})
}

func Test_dbTest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット番号から test データベース名を組み立てる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "wt3_test", dbTest(3))
		})
	})
}

func Test_schemaGenDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット番号からスキーマ生成用データベース名を組み立てる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "gen_schema_wt3", schemaGenDB(3))
		})
	})
}

func Test_serveProject(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット番号から serve 用 compose プロジェクト名を組み立てる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "gobp-wt-3", serveProject(3))
		})
	})
}

func Test_downCommand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットの app プロジェクトと profile を指定した down を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				"COMPOSE_PROJECT_NAME=gobp-wt-3 docker compose --profile development -f docker-compose.yaml down", downCommand(3))
		})
	})
}

package dbslot

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mock_dbslot "go-boilerplate/internal/cli/dbslot/mock"
	"go-boilerplate/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// recordingAdmin は、台帳の記録だけを、本物と同じ決まりで持つ DBAdmin です。
// 記録のほかの操作は、埋め込んだ mock の期待に従います。
type recordingAdmin struct {
	*mock_dbslot.MockDBAdmin

	mu       sync.Mutex
	recorded string
}

func (a *recordingAdmin) RecordedRegistry(context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.recorded, nil
}

func (a *recordingAdmin) RecordRegistry(_ context.Context, dir string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.recorded == "" {
		a.recorded = dir
	}

	return a.recorded, nil
}

func (a *recordingAdmin) ReplaceRegistry(_ context.Context, from, to string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.recorded != from {
		return false, nil
	}
	a.recorded = to

	return true, nil
}

// realTempDir は、リンクを含まない一時フォルダを返します（macOS の一時フォルダは、リンクの先に在るため）。
func realTempDir(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	return dir
}

// newRecordingPool は、recorded が記録された PostgreSQL を使う Pool を返します。空なら、まだ記録がありません。
func newRecordingPool(t *testing.T, poolDir, recorded string,
) (*Pool, *recordingAdmin, *mock_dbslot.MockCompose, *bytes.Buffer) {
	t.Helper()

	ctrl := gomock.NewController(t)
	admin := &recordingAdmin{MockDBAdmin: mock_dbslot.NewMockDBAdmin(ctrl), recorded: recorded}
	comp := mock_dbslot.NewMockCompose(ctrl)
	reg := NewRegistry(poolDir, t.TempDir(), "branch", 30*time.Minute, 8, func() time.Time { return time.Unix(1_000_000, 0) })
	logbuf := &bytes.Buffer{}
	cfg := Config{Root: reg.owner, SharedProject: "gobp-shared", APIBasePort: 8080}

	return NewPool(
		reg,
		PoolLocks{SchemaGen: NewSchemaGenLocks(t.TempDir()), SlotUse: NewSlotUseLocks(t.TempDir())},
		admin,
		comp,
		cfg,
		io.Discard,
		logbuf,
	), admin, comp, logbuf
}

func lastLine(log *bytes.Buffer) string {
	lines := strings.Split(strings.TrimRight(log.String(), "\n"), "\n")

	return lines[len(lines)-1]
}

func TestPool_requireRegistry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録が無ければ、この checkout の台帳を記録して通す", func(t *testing.T) {
			t.Parallel()

			dir := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, dir, "")

			require.NoError(t, pool.requireRegistry(context.Background()))

			assert.Equal(t, dir, admin.recorded)
		})

		t.Run("記録された台帳と同じなら、記録を変えずに通す", func(t *testing.T) {
			t.Parallel()

			dir := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, dir, dir)

			require.NoError(t, pool.requireRegistry(context.Background()))

			assert.Equal(t, dir, admin.recorded)
		})

		t.Run("同時に最初の記録をしても、通るのは片方の台帳だけである", func(t *testing.T) {
			t.Parallel()

			first, admin, _, _ := newRecordingPool(t, realTempDir(t), "")
			second, _, _, _ := newRecordingPool(t, realTempDir(t), "")
			second.admin = admin

			results := make(chan error, 2)
			for _, pool := range []*Pool{first, second} {
				go func() { results <- pool.requireRegistry(context.Background()) }()
			}
			errs := []error{<-results, <-results}

			if errs[0] == nil {
				errs[0], errs[1] = errs[1], errs[0]
			}
			require.ErrorIs(t, errs[0], errOtherRegistry)
			require.NoError(t, errs[1])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の台帳が記録されていれば、使うべき場所を示して断り、記録は変えない", func(t *testing.T) {
			t.Parallel()

			recorded := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), recorded)

			err := pool.requireRegistry(context.Background())

			require.ErrorIs(t, err, errOtherRegistry)
			require.ErrorContains(t, err, recorded)
			require.ErrorContains(t, err, "GOBP_DB_POOL_DIR")
			assert.Equal(t, recorded, admin.recorded)
		})

		t.Run("記録された場所が、この checkout の台帳へのリンクに替わっていれば、記録した台帳ではないので断る", func(t *testing.T) {
			t.Parallel()

			own := realTempDir(t)
			recorded := filepath.Join(realTempDir(t), "pool")
			require.NoError(t, os.Symlink(own, recorded))
			pool, _, _, _ := newRecordingPool(t, own, recorded)

			require.ErrorIs(t, pool.requireRegistry(context.Background()), errOtherRegistry)
		})

		t.Run("記録された台帳のフォルダが消えていても、自動では移さない", func(t *testing.T) {
			t.Parallel()

			recorded := filepath.Join(realTempDir(t), "gone")
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), recorded)

			require.ErrorIs(t, pool.requireRegistry(context.Background()), errOtherRegistry)

			assert.Equal(t, recorded, admin.recorded)
			assert.NoDirExists(t, recorded)
		})

		t.Run("記録を読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _, _ := newRecordingPool(t, realTempDir(t), "")
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().RecordedRegistry(gomock.Any()).Return("", errBoom)
			pool.admin = admin

			require.ErrorIs(t, pool.requireRegistry(context.Background()), errBoom)
		})
	})
}

func TestPool_recordFirst(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("この checkout の台帳が既定の場所なら、リンクを含む書き方でも、リースが在っても記録する", func(t *testing.T) {
			t.Parallel()

			parent := realTempDir(t)
			own := filepath.Join(parent, "pool")
			require.NoError(t, os.Mkdir(own, dirPerm))
			link := filepath.Join(realTempDir(t), "alias")
			require.NoError(t, os.Symlink(parent, link))
			leaseAt(t, own, "/w/other", 1, time.Unix(1_000_000, 0))
			pool, _, _, _ := newRecordingPool(t, own, "")
			pool.cfg.DefaultRegistries = []string{filepath.Join(link, "pool"), filepath.Join(parent, "missing")}

			got, err := pool.recordFirst(context.Background())

			require.NoError(t, err)
			assert.Equal(t, own, got)
		})

		t.Run("ほかの checkout が先に記録していれば、そちらを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _, _ := newRecordingPool(t, realTempDir(t), "")
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().RecordRegistry(gomock.Any(), pool.reg.dir).Return("/winner", nil)
			pool.admin = admin

			got, err := pool.recordFirst(context.Background())

			require.NoError(t, err)
			assert.Equal(t, "/winner", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("この checkout の台帳が先頭の既定の場所でも、もう一方にリースが在れば、期限切れでも記録しない", func(t *testing.T) {
			t.Parallel()

			own, fallback := realTempDir(t), realTempDir(t)
			leaseAt(t, fallback, "/w/expired", 3, time.Unix(1, 0))
			pool, admin, _, _ := newRecordingPool(t, own, "")
			pool.cfg.DefaultRegistries = []string{own, fallback}

			_, err := pool.recordFirst(context.Background())

			require.ErrorIs(t, err, errDefaultRegistryInUse)
			require.ErrorContains(t, err, "slot 3 held by /w/expired")
			assert.Empty(t, admin.recorded)
		})

		t.Run("既定の台帳を読めなければ、記録しない", func(t *testing.T) {
			t.Parallel()

			broken := filepath.Join(realTempDir(t), "file")
			require.NoError(t, os.WriteFile(broken, nil, filePerm))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), "")
			pool.cfg.DefaultRegistries = []string{broken}

			_, err := pool.recordFirst(context.Background())

			require.ErrorContains(t, err, "failed to read pool dir")
			assert.Empty(t, admin.recorded)
		})
	})
}

func TestPool_pinRegistry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定した後に途中のリンクが替わっても、固定した台帳を使い続ける", func(t *testing.T) {
			t.Parallel()

			first, second := realTempDir(t), realTempDir(t)
			link := filepath.Join(realTempDir(t), "current")
			require.NoError(t, os.Symlink(first, link))
			pool, _, _, _ := newRecordingPool(t, filepath.Join(link, "pool"), "")

			require.NoError(t, pool.pinRegistry())
			require.NoError(t, os.Remove(link))
			require.NoError(t, os.Symlink(second, link))

			acquireFresh(t, pool.reg, 1)
			assert.DirExists(t, filepath.Join(first, "pool", "slot-1.lock"))
			assert.NoDirExists(t, filepath.Join(second, "pool"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳のフォルダがリンクなら断る", func(t *testing.T) {
			t.Parallel()

			link := filepath.Join(realTempDir(t), "link")
			require.NoError(t, os.Symlink(realTempDir(t), link))
			pool, _, _, _ := newRecordingPool(t, link, "")

			require.ErrorIs(t, pool.pinRegistry(), errPoolDirSymlink)
		})
	})
}

func TestPool_MoveRegistry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元の台帳が空なら記録を替え、以後は新しい台帳だけが通る", func(t *testing.T) {
			t.Parallel()

			from, to := realTempDir(t), realTempDir(t)
			pool, admin, comp, logbuf := newRecordingPool(t, to, from)
			comp.EXPECT().UpSharedDB(gomock.Any(), "gobp-shared").Return(nil)
			before, _, _, _ := newRecordingPool(t, from, "")
			before.admin = admin
			require.NoError(t, before.requireRegistry(context.Background()))

			require.NoError(t, pool.MoveRegistry(context.Background()))

			require.NoError(t, pool.requireRegistry(context.Background()))
			require.ErrorIs(t, before.requireRegistry(context.Background()), errOtherRegistry)
			assert.Equal(t, "[db-slot] moved the registry to "+to, lastLine(logbuf))
		})

		t.Run("記録が無ければ、この checkout の台帳を記録する", func(t *testing.T) {
			t.Parallel()

			dir := realTempDir(t)
			pool, admin, comp, _ := newRecordingPool(t, dir, "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			require.NoError(t, pool.MoveRegistry(context.Background()))

			assert.Equal(t, dir, admin.recorded)
		})

		t.Run("すでに自分の台帳なら、リースが在っても何も変えずに終わる", func(t *testing.T) {
			t.Parallel()

			dir := realTempDir(t)
			leaseAt(t, dir, "/w/other", 1, time.Unix(1_000_000, 0))
			pool, admin, comp, logbuf := newRecordingPool(t, dir, dir)
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			require.NoError(t, pool.MoveRegistry(context.Background()))

			assert.Equal(t, dir, admin.recorded)
			assert.Contains(t, logbuf.String(), "nothing to move")
		})

		t.Run("移す先が、消えた元の台帳の下に在っても、リースを確かめずに移したことを最後の行で示す", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "gone")
			to := filepath.Join(from, "new")
			pool, admin, comp, logbuf := newRecordingPool(t, to, from)
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			require.NoError(t, pool.MoveRegistry(context.Background()))

			assert.Equal(t, to, admin.recorded)
			assert.Equal(t, "[db-slot] moved the registry to "+to+" WITHOUT checking the leases of "+from, lastLine(logbuf))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("deploy 系 env では実行を拒否する", func(t *testing.T) {
			t.Parallel()

			pool, _, _, _ := newRecordingPool(t, realTempDir(t), "")
			pool.cfg.APPEnv = config.EnvProduction

			require.ErrorIs(t, pool.MoveRegistry(context.Background()), errDeployEnvRefused)
		})

		t.Run("台帳のフォルダがリンクなら、記録せずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			link := filepath.Join(realTempDir(t), "link")
			require.NoError(t, os.Symlink(realTempDir(t), link))
			pool, admin, comp, _ := newRecordingPool(t, link, "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			require.ErrorIs(t, pool.MoveRegistry(context.Background()), errPoolDirSymlink)

			assert.Empty(t, admin.recorded)
		})

		t.Run("共有 DB を起動できなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, admin, comp, _ := newRecordingPool(t, realTempDir(t), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(errBoom)

			require.ErrorIs(t, pool.MoveRegistry(context.Background()), errBoom)

			assert.Empty(t, admin.recorded)
		})

		t.Run("記録を読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, comp, _ := newRecordingPool(t, realTempDir(t), "")
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().RecordedRegistry(gomock.Any()).Return("", errBoom)
			pool.admin = admin

			require.ErrorIs(t, pool.MoveRegistry(context.Background()), errBoom)
		})

		t.Run("元の台帳の場所を調べられなければ、記録を替えずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realTempDir(t), "file")
			require.NoError(t, os.WriteFile(file, nil, filePerm))
			from := filepath.Join(file, "pool")
			pool, admin, comp, _ := newRecordingPool(t, realTempDir(t), from)
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			err := pool.MoveRegistry(context.Background())

			require.ErrorContains(t, err, "failed to inspect the recorded lease registry")
			assert.Equal(t, from, admin.recorded)
		})

		t.Run("最初の記録を断られたら、移したことにせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			fallback := realTempDir(t)
			leaseAt(t, fallback, "/w/other", 1, time.Unix(1_000_000, 0))
			pool, admin, comp, _ := newRecordingPool(t, realTempDir(t), "")
			pool.cfg.DefaultRegistries = []string{fallback}
			comp.EXPECT().UpSharedDB(gomock.Any(), gomock.Any()).Return(nil)

			require.ErrorIs(t, pool.MoveRegistry(context.Background()), errDefaultRegistryInUse)

			assert.Empty(t, admin.recorded)
		})
	})
}

func TestPool_replaceRegistry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元の台帳のロックを持ったまま、記録を替える", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, _, _, _ := newRecordingPool(t, realTempDir(t), from)
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().ReplaceRegistry(gomock.Any(), from, pool.reg.dir).DoAndReturn(
				func(context.Context, string, string) (bool, error) {
					requireScanLocked(t, pool.reg.at(from))

					return true, nil
				},
			)
			pool.admin = admin

			require.NoError(t, pool.replaceRegistry(context.Background(), from, false))

			requireScanUnlocked(t, pool.reg.at(from))
		})

		t.Run("元の台帳のフォルダが無ければ、最後の行でも、リースを確かめずに移したことを示す", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "gone")
			pool, admin, _, logbuf := newRecordingPool(t, realTempDir(t), from)

			require.NoError(t, pool.replaceRegistry(context.Background(), from, true))

			assert.Equal(t, pool.reg.dir, admin.recorded)
			assert.Contains(t, logbuf.String(), from+" did not exist, so its leases cannot be checked\n")
			assert.Equal(t,
				"[db-slot] moved the registry to "+pool.reg.dir+" WITHOUT checking the leases of "+from, lastLine(logbuf))
		})

		t.Run("コマンドの始めには在った元の台帳が、途中で消えていても、最後の行でそのことを示す", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "gone")
			pool, _, _, logbuf := newRecordingPool(t, realTempDir(t), from)

			require.NoError(t, pool.replaceRegistry(context.Background(), from, false))

			assert.Contains(t, lastLine(logbuf), "WITHOUT checking the leases of "+from)
		})

		t.Run("元の台帳のフォルダが無くても、作ってロックを持ったまま記録を替える", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "gone")
			pool, _, _, _ := newRecordingPool(t, realTempDir(t), from)
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().ReplaceRegistry(gomock.Any(), from, pool.reg.dir).DoAndReturn(
				func(context.Context, string, string) (bool, error) {
					requireScanLocked(t, pool.reg.at(from))

					return true, nil
				},
			)
			pool.admin = admin

			require.NoError(t, pool.replaceRegistry(context.Background(), from, true))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元の台帳にリースが在れば、期限切れでも上限を超える番号でも、片付け方を示して断る", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			leaseAt(t, from, "/w/gone", 99, time.Unix(1, 0))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			err := pool.replaceRegistry(context.Background(), from, false)

			require.ErrorIs(t, err, errRegistryNotEmpty)
			require.ErrorContains(t, err, "slot 99 held by /w/gone ("+filepath.Join(from, "slot-99.lock")+")")
			require.ErrorContains(t, err, "GOBP_DB_POOL_DIR="+from)
			assert.Equal(t, from, admin.recorded)
			requireScanUnlocked(t, pool.reg.at(from))
		})

		t.Run("ロックを待つ間に元の台帳でリースが取られたら、移さない", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)
			old := pool.reg.at(from)
			unlock, err := old.Lock()
			require.NoError(t, err)
			waiting := make(chan struct{})
			beforeLock(pool, sync.OnceFunc(func() { close(waiting) }))

			moved := make(chan error, 1)
			go func() { moved <- pool.replaceRegistry(context.Background(), from, false) }()
			<-waiting
			leaseAt(t, from, "/w/other", 1, time.Unix(1_000_000, 0))
			unlock()

			require.ErrorIs(t, <-moved, errRegistryNotEmpty)
			assert.Equal(t, from, admin.recorded)
		})

		t.Run("元の台帳を読めなければ断る", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(from, "slot-99999999999999999999.lock"), dirPerm))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			require.ErrorContains(t, pool.replaceRegistry(context.Background(), from, false), "unexpected slot lock")

			assert.Equal(t, from, admin.recorded)
		})

		t.Run("元の台帳がリンクに替わっていれば、直し方を示して断る", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "link")
			require.NoError(t, os.Symlink(realTempDir(t), from))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			err := pool.replaceRegistry(context.Background(), from, false)

			require.ErrorIs(t, err, errPoolDirSymlink)
			require.ErrorContains(t, err, "put its original directory back there")
			assert.Equal(t, from, admin.recorded)
		})

		t.Run("元の台帳のロックを取れなければ断る", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)
			blockScanLock(t, pool.reg.at(from))

			require.ErrorContains(t, pool.replaceRegistry(context.Background(), from, false), "failed to open scan lock")

			assert.Equal(t, from, admin.recorded)
		})

		t.Run("ロックを取る前に記録が替わっていれば、上書きせずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), "/elsewhere")

			require.ErrorIs(t, pool.replaceRegistry(context.Background(), from, false), errRegistryChanged)

			assert.Equal(t, "/elsewhere", admin.recorded)
		})

		t.Run("記録を書き換えられなければ、移したと示さずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, _, _, logbuf := newRecordingPool(t, realTempDir(t), from)
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().ReplaceRegistry(gomock.Any(), from, pool.reg.dir).Return(false, errBoom)
			pool.admin = admin

			require.ErrorIs(t, pool.replaceRegistry(context.Background(), from, false), errBoom)

			assert.NotContains(t, logbuf.String(), "moved the registry")
		})
	})
}

func Test_isMissing(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いフォルダだけを true とし、記録が無い場合は false とする", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for path, want := range map[string]bool{"": false, dir: false, filepath.Join(dir, "gone"): true} {
				got, err := isMissing(path)

				require.NoError(t, err)
				assert.Equal(t, want, got, path)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("調べられなければ、無いとみなさずエラーを返す", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "file")
			require.NoError(t, os.WriteFile(file, nil, filePerm))

			_, err := isMissing(filepath.Join(file, "pool"))

			require.ErrorContains(t, err, "failed to inspect the recorded lease registry")
		})
	})
}

func Test_describeLeases(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("持ち主を読み取れないリースも、番号とフォルダを示す", func(t *testing.T) {
			t.Parallel()

			got := describeLeases(&Registry{dir: "/pool"}, []Meta{{Slot: 1, Owner: "/w/a"}, {Slot: 2}})

			assert.Equal(t, "slot 1 held by /w/a (/pool/slot-1.lock); slot 2 held by unknown (/pool/slot-2.lock); "+
				"run `make slot-free` with GOBP_DB_POOL_DIR=/pool in each of those checkouts "+
				"or delete the lease directory when its checkout no longer exists, or when it has no .gobp-db-slot and no slot-acquire is running in it", got)
		})
	})
}

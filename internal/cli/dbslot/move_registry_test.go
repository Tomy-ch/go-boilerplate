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

	return NewPool(reg, NewSchemaGenLocks(t.TempDir()), admin, comp, cfg, io.Discard, logbuf), admin, comp, logbuf
}

// lastLine は、進捗ログの最後の 1 行を返します。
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

		t.Run("途中のフォルダがリンクで、別の書き方になっていても、同じフォルダなら通す", func(t *testing.T) {
			t.Parallel()

			parent := realTempDir(t)
			dir := filepath.Join(parent, "pool")
			require.NoError(t, os.Mkdir(dir, dirPerm))
			link := filepath.Join(realTempDir(t), "alias")
			require.NoError(t, os.Symlink(parent, link))
			pool, _, _, _ := newRecordingPool(t, filepath.Join(link, "pool"), dir)

			require.NoError(t, pool.requireRegistry(context.Background()))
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

		t.Run("記録された台帳のフォルダが消えていても、自動では移さない", func(t *testing.T) {
			t.Parallel()

			recorded := filepath.Join(realTempDir(t), "gone")
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), recorded)

			require.ErrorIs(t, pool.requireRegistry(context.Background()), errOtherRegistry)

			assert.Equal(t, recorded, admin.recorded)
			assert.NoDirExists(t, recorded)
		})

		t.Run("台帳の置き場所を確かめられなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _, _ := newRecordingPool(t, filepath.Join(realTempDir(t), "gone"), "")

			require.ErrorContains(t, pool.requireRegistry(context.Background()), "failed to locate the pool dir")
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

func TestPool_recordedRegistry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録があれば、既定の台帳にリースが在っても、それを返す", func(t *testing.T) {
			t.Parallel()

			fallback := realTempDir(t)
			leaseAt(t, fallback, "/w/other", 1, time.Unix(1_000_000, 0))
			pool, _, _, _ := newRecordingPool(t, realTempDir(t), "/recorded")
			pool.cfg.DefaultRegistries = []string{fallback}

			got, err := pool.recordedRegistry(context.Background(), "/own")

			require.NoError(t, err)
			assert.Equal(t, "/recorded", got)
		})

		t.Run("この checkout の台帳が既定の場所なら、自分のリースが在っても記録する", func(t *testing.T) {
			t.Parallel()

			own := realTempDir(t)
			leaseAt(t, own, "/w/other", 1, time.Unix(1_000_000, 0))
			pool, _, _, _ := newRecordingPool(t, own, "")
			pool.cfg.DefaultRegistries = []string{own, filepath.Join(realTempDir(t), "missing")}

			got, err := pool.recordedRegistry(context.Background(), own)

			require.NoError(t, err)
			assert.Equal(t, own, got)
		})

		t.Run("ほかの checkout が先に記録していれば、そちらを返す", func(t *testing.T) {
			t.Parallel()

			pool, _, _, _ := newRecordingPool(t, realTempDir(t), "")
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().RecordedRegistry(gomock.Any()).Return("", nil)
			admin.EXPECT().RecordRegistry(gomock.Any(), "/own").Return("/winner", nil)
			pool.admin = admin

			got, err := pool.recordedRegistry(context.Background(), "/own")

			require.NoError(t, err)
			assert.Equal(t, "/winner", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの既定の場所のどれかにリースが在れば、期限切れでも、番号と持ち主を示して記録しない", func(t *testing.T) {
			t.Parallel()

			fallback := realTempDir(t)
			leaseAt(t, fallback, "/w/expired", 3, time.Unix(1, 0))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), "")
			pool.cfg.DefaultRegistries = []string{realTempDir(t), fallback}

			_, err := pool.recordedRegistry(context.Background(), "/own")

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

			_, err := pool.recordedRegistry(context.Background(), "/own")

			require.ErrorContains(t, err, "failed to read pool dir")
			assert.Empty(t, admin.recorded)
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
			pool, admin, _, _ := newRecordingPool(t, link, "")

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
			admin.EXPECT().ReplaceRegistry(gomock.Any(), from, "/new").DoAndReturn(
				func(context.Context, string, string) (bool, error) {
					requireScanLocked(t, pool.reg.at(from))

					return true, nil
				},
			)
			pool.admin = admin

			require.NoError(t, pool.replaceRegistry(context.Background(), from, "/new"))

			requireScanUnlocked(t, pool.reg.at(from))
		})

		t.Run("元の台帳のフォルダが無ければ、最後の行でも、リースを確かめずに移したことを示す", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "gone")
			pool, admin, _, logbuf := newRecordingPool(t, realTempDir(t), from)

			require.NoError(t, pool.replaceRegistry(context.Background(), from, "/new"))

			assert.Equal(t, "/new", admin.recorded)
			assert.Contains(t, logbuf.String(), from+" does not exist, so its leases cannot be checked\n")
			assert.Equal(t, "[db-slot] moved the registry to /new WITHOUT checking the leases of "+from, lastLine(logbuf))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元の台帳にリースが在れば、期限切れでも上限を超える番号でも、片付け方を示して断る", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			leaseAt(t, from, "/w/gone", 99, time.Unix(1, 0))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			err := pool.replaceRegistry(context.Background(), from, "/new")

			require.ErrorIs(t, err, errRegistryNotEmpty)
			require.ErrorContains(t, err, "slot 99 held by /w/gone ("+filepath.Join(from, "slot-99.lock")+")")
			require.ErrorContains(t, err, "GOBP_DB_POOL_DIR="+from)
			assert.Equal(t, from, admin.recorded)
			requireScanUnlocked(t, pool.reg.at(from))
		})

		t.Run("元の台帳を読めなければ断る", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(from, "slot-99999999999999999999.lock"), dirPerm))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			require.ErrorContains(t, pool.replaceRegistry(context.Background(), from, "/new"), "unexpected slot lock")

			assert.Equal(t, from, admin.recorded)
		})

		t.Run("元の台帳の場所を調べられなければ断る", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realTempDir(t), "file")
			require.NoError(t, os.WriteFile(file, nil, filePerm))
			from := filepath.Join(file, "pool")
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			err := pool.replaceRegistry(context.Background(), from, "/new")

			require.ErrorContains(t, err, "failed to inspect the recorded lease registry")
			assert.Equal(t, from, admin.recorded)
		})

		t.Run("元の台帳がリンクに替わっていれば断る", func(t *testing.T) {
			t.Parallel()

			from := filepath.Join(realTempDir(t), "link")
			require.NoError(t, os.Symlink(realTempDir(t), from))
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)

			require.ErrorIs(t, pool.replaceRegistry(context.Background(), from, "/new"), errPoolDirSymlink)

			assert.Equal(t, from, admin.recorded)
		})

		t.Run("元の台帳のロックを取れなければ断る", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), from)
			blockScanLock(t, pool.reg.at(from))

			require.ErrorContains(t, pool.replaceRegistry(context.Background(), from, "/new"), "failed to open scan lock")

			assert.Equal(t, from, admin.recorded)
		})

		t.Run("ロックを取る前に記録が替わっていれば、上書きせずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, admin, _, _ := newRecordingPool(t, realTempDir(t), "/elsewhere")

			require.ErrorIs(t, pool.replaceRegistry(context.Background(), from, "/new"), errRegistryChanged)

			assert.Equal(t, "/elsewhere", admin.recorded)
		})

		t.Run("記録を書き換えられなければ、移したと示さずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			from := realTempDir(t)
			pool, _, _, logbuf := newRecordingPool(t, realTempDir(t), from)
			admin := mock_dbslot.NewMockDBAdmin(gomock.NewController(t))
			admin.EXPECT().ReplaceRegistry(gomock.Any(), from, "/new").Return(false, errBoom)
			pool.admin = admin

			require.ErrorIs(t, pool.replaceRegistry(context.Background(), from, "/new"), errBoom)

			assert.NotContains(t, logbuf.String(), "moved the registry")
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
				"run `make slot-free` with GOBP_DB_POOL_DIR=/pool in each of those checkouts, "+
				"or delete the lease directory when its checkout no longer exists", got)
		})
	})
}

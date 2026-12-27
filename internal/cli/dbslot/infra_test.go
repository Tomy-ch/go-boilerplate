package dbslot

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	mock_dbslot "go-boilerplate/internal/cli/dbslot/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type guardFixture struct {
	guard *InfraGuard
	admin *mock_dbslot.MockDBAdmin
	comp  *mock_dbslot.MockCompose
	root  string
	pool  string
	out   *bytes.Buffer
	log   *bytes.Buffer
}

func newGuardFixture(t *testing.T) guardFixture {
	t.Helper()

	ctrl := gomock.NewController(t)
	f := guardFixture{
		admin: mock_dbslot.NewMockDBAdmin(ctrl), comp: mock_dbslot.NewMockCompose(ctrl),
		root: t.TempDir(), pool: filepath.Join(t.TempDir(), "pool"),
		out: &bytes.Buffer{}, log: &bytes.Buffer{},
	}
	now := func() time.Time { return time.Unix(1_000_000, 0) }
	reg := NewRegistry(f.pool, f.root, "b", time.Hour, 3, now)
	f.guard = NewInfraGuard(Config{Root: f.root, SharedProject: "gobp-shared"}, reg, f.comp, f.admin, f.out, f.log)

	return f
}

// running は、docker が rows（プロジェクト・サービス・起動した場所）を返すようにします。
func (f guardFixture) running(rows ...[]string) {
	f.comp.EXPECT().RunningLabels(gomock.Any(), labelProject, labelService, labelWorkingDir).Return(rows, nil)
}

func sharedDatabase() []string { return []string{"gobp-shared", "database", "/w/other"} }

func TestNewInfraGuard(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した依存を保持する", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			assert.Equal(t, f.root, f.guard.cfg.Root)
			assert.Equal(t, f.pool, f.guard.reg.dir)
			assert.Same(t, f.comp, f.guard.comp)
			assert.Same(t, f.admin, f.guard.admin)
			assert.Same(t, f.out, f.guard.out)
			assert.Same(t, f.log, f.guard.logw)
		})
	})
}

func TestInfraGuard_PrintFlag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかに使っている checkout が無ければ、空行だけを出す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.running()

			require.NoError(t, f.guard.PrintFlag(t.Context(), Values{Git: GitMainCheckout}))
			assert.Equal(t, "\n", f.out.String())
			assert.Empty(t, f.log.String())
		})

		t.Run("使用中なら --no-recreate だけを標準出力に出し、使っている相手と反映の方法は別に示す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			leaseAt(t, f.pool, "/w/other", 2, time.Unix(1_000_000, 0))
			f.running()

			require.NoError(t, f.guard.PrintFlag(t.Context(), Values{Git: GitMainCheckout}))
			assert.Equal(t, "--no-recreate\n", f.out.String())
			assert.Contains(t, f.log.String(), "スロット 2: /w/other")
			assert.Contains(t, f.log.String(), "INFRA_NO_RECREATE=")
		})

		t.Run("リンク worktree では、使用中かを調べずに --no-recreate を出す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			require.NoError(t, f.guard.PrintFlag(t.Context(), Values{Git: GitLinkedWorktree, InfraNoRecreate: noRecreateFlag}))
			assert.Equal(t, "--no-recreate\n", f.out.String())
			assert.Empty(t, f.log.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フラグを書けなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.guard.out = writerFunc(func([]byte) (int, error) { return 0, io.ErrClosedPipe })

			require.ErrorIs(t, f.guard.PrintFlag(t.Context(), Values{InfraNoRecreate: noRecreateFlag}), io.ErrClosedPipe)
		})
	})
}

func TestInfraGuard_users(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自分のリース・アプリ・接続だけなら空を返す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			leaseAt(t, f.pool, f.root, 3, time.Unix(1_000_000, 0))
			f.running(sharedDatabase(), []string{"gobp-wt-3", "api_server", f.root})
			f.admin.EXPECT().ConnectedDatabases(gomock.Any()).Return([]string{"gen_schema_wt3", "postgres", "wt3_local", "wt3_test"}, nil)

			assert.Empty(t, f.guard.users(t.Context(), Values{DBLocal: "wt3_local", DBTest: "wt3_test", SchemaGenDB: "gen_schema_wt3"}))
		})

		t.Run("リース・アプリ・接続のそれぞれから、ほかの checkout を挙げる", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			leaseAt(t, f.pool, "/w/lease", 1, time.Unix(1_000_000, 0))
			f.running(sharedDatabase(), []string{"gobp-app-x", "api_server", "/w/app"})
			f.admin.EXPECT().ConnectedDatabases(gomock.Any()).Return([]string{"wt5_local"}, nil)

			assert.Equal(t, []string{
				"スロット 1: /w/lease", "アプリ gobp-app-x: /w/app", "接続中のデータベース: wt5_local",
			}, f.guard.users(t.Context(), Values{DBLocal: "local"}))
		})

		t.Run("期限の切れたリースでも、接続が残っていれば使用中とみなす", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			leaseAt(t, f.pool, "/w/other", 5, time.Unix(1, 0))
			f.running(sharedDatabase())
			f.admin.EXPECT().ConnectedDatabases(gomock.Any()).Return([]string{"gen_schema_wt5"}, nil)

			assert.Equal(t, []string{"接続中のデータベース: gen_schema_wt5"}, f.guard.users(t.Context(), Values{}))
		})

		t.Run("共有の PostgreSQL が動いていなければ、接続を調べない", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.running([]string{"gobp-shared", "garage", "/w/other"})

			assert.Empty(t, f.guard.users(t.Context(), Values{}))
		})

		t.Run("docker と PostgreSQL を待つ時間に上限を付ける", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			requireBounded := func(ctx context.Context) {
				deadline, ok := ctx.Deadline()
				assert.True(t, ok)
				assert.LessOrEqual(t, time.Until(deadline), infraCheckTimeout)
			}
			f.comp.EXPECT().RunningLabels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, _ ...string) ([][]string, error) {
					requireBounded(ctx)

					return [][]string{sharedDatabase()}, nil
				})
			f.admin.EXPECT().ConnectedDatabases(gomock.Any()).DoAndReturn(func(ctx context.Context) ([]string, error) {
				requireBounded(ctx)

				return nil, nil
			})

			assert.Empty(t, f.guard.users(t.Context(), Values{}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("台帳を読めなければ使用中とみなす", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			breakMeta(t, leaseAt(t, f.pool, "/w/other", 1, time.Unix(1_000_000, 0)), 1)
			f.running()

			users := f.guard.users(t.Context(), Values{})
			require.Len(t, users, 1)
			assert.Contains(t, users[0], "スロットの台帳を読めません")
		})

		t.Run("docker を確かめられなければ使用中とみなす", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.comp.EXPECT().RunningLabels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errBoom)

			users := f.guard.users(t.Context(), Values{})
			require.Len(t, users, 1)
			assert.Contains(t, users[0], "docker のコンテナを確かめられません")
		})

		t.Run("動いている PostgreSQL の接続を確かめられなければ使用中とみなす", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.running(sharedDatabase())
			f.admin.EXPECT().ConnectedDatabases(gomock.Any()).Return(nil, errBoom)

			users := f.guard.users(t.Context(), Values{})
			require.Len(t, users, 1)
			assert.Contains(t, users[0], "データベースの接続を確かめられません")
		})
	})
}

func TestInfraGuard_runningContainers(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルの値を、プロジェクト・サービス・起動した場所として読む", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.running([]string{"p", "s", "/w"})

			got, err := f.guard.runningContainers(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []runningContainer{{project: "p", service: "s", workingDir: "/w"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルの数が違えばエラーを返す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.running([]string{"p", "s"})

			_, err := f.guard.runningContainers(t.Context())
			require.ErrorIs(t, err, errUnexpectedLabels)
		})

		t.Run("docker の失敗をそのまま返す", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)
			f.comp.EXPECT().RunningLabels(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errBoom)

			_, err := f.guard.runningContainers(t.Context())
			require.ErrorIs(t, err, errBoom)
		})
	})
}

func TestInfraGuard_otherApps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("プロジェクト名が自分と同じでも、起動した場所が違えばほかの checkout とみなす", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			assert.Equal(t, []string{"アプリ gobp-app-x: /w/clone/x"}, f.guard.otherApps([]runningContainer{
				{project: "gobp-app-x", service: "api_server", workingDir: f.root},
				{project: "gobp-app-x", service: "api_server", workingDir: "/w/clone/x"},
			}))
		})

		t.Run("同じアプリのコンテナは 1 つにまとめる", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			assert.Equal(t, []string{"アプリ gobp-wt-2: /w/two"}, f.guard.otherApps([]runningContainer{
				{project: "gobp-wt-2", service: "api_server", workingDir: "/w/two"},
				{project: "gobp-wt-2", service: "mock_auth_server", workingDir: "/w/two"},
			}))
		})

		t.Run("起動した場所の分からないアプリは、ほかの checkout とみなす", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			assert.Equal(t, []string{"アプリ gobp-wt-2: （起動した場所が分かりません）"},
				f.guard.otherApps([]runningContainer{{project: "gobp-wt-2"}}))
		})

		t.Run("アプリでないプロジェクトは数えない", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			assert.Empty(t, f.guard.otherApps([]runningContainer{
				{project: "gobp-shared", service: "database", workingDir: "/w/other"},
				{project: "another-product", service: "web", workingDir: "/w/another"},
			}))
		})
	})
}

func TestInfraGuard_isSharedDatabase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("共有プロジェクトの database だけを true とする", func(t *testing.T) {
			t.Parallel()

			f := newGuardFixture(t)

			assert.True(t, f.guard.isSharedDatabase(runningContainer{project: "gobp-shared", service: "database"}))
			assert.False(t, f.guard.isSharedDatabase(runningContainer{project: "gobp-shared", service: "garage"}))
			assert.False(t, f.guard.isSharedDatabase(runningContainer{project: "another-product", service: "database"}))
		})
	})
}

func Test_otherSlotDatabases(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのスロットのデータベースだけを挙げる", func(t *testing.T) {
			t.Parallel()

			got := otherSlotDatabases(
				[]string{"gen_schema", "gen_schema_wt4", "local", "postgres", "test", "wt3_local", "wt4_local", "wt4_test", "wt4_test_old"},
				Values{DBLocal: "wt3_local", DBTest: "wt3_test", SchemaGenDB: "gen_schema_wt3"},
			)

			assert.Equal(t, []string{
				"接続中のデータベース: gen_schema_wt4", "接続中のデータベース: wt4_local", "接続中のデータベース: wt4_test",
			}, got)
		})
	})
}

func Test_sameDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シンボリックリンク越しでも、同じディレクトリなら true を返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			link := filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(dir, link))

			assert.True(t, sameDir(link, dir))
			assert.False(t, sameDir(t.TempDir(), dir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いディレクトリは、名前が同じときだけ true を返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			gone := filepath.Join(dir, "gone")

			assert.True(t, sameDir(gone, gone))
			assert.False(t, sameDir(gone, dir))
			assert.False(t, sameDir(dir, gone))
		})
	})
}

package dbslot

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// slotFileContent は、スロット 3 を保持した状態の .gobp-db-slot です。
const slotFileContent = "SLOT=3\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n" +
	"API_HOST_PORT=8083\nMOCK_AUTH_HOST_PORT=2013\nCOMPOSE_PROJECT_NAME=gobp-shared\nSERVE_PROJECT=gobp-wt-3\n"

// errGitFailed は、git コマンドが失敗したことを表すテスト用のエラー。
var errGitFailed = xerrors.New("exit status 128")

// probeStub は、git の 4 通りの応答（不在 / 非リポジトリ / 主 checkout / リンク worktree）を作ります。
type probeStub struct {
	lookErr     error
	dirs        string
	dirsErr     error
	hasGitEntry bool
}

func (s probeStub) probe() *GitProbe {
	return &GitProbe{
		LookGit:     func() error { return s.lookErr },
		GitDirs:     func(context.Context, string) (string, error) { return s.dirs, s.dirsErr },
		HasGitEntry: func(string) bool { return s.hasGitEntry },
	}
}

// newResolver は、宣言どおりのスロットをリースしている Resolver と出力バッファを返します。
func newResolver(t *testing.T, root string, stub probeStub) (*Resolver, *bytes.Buffer) {
	t.Helper()

	return newResolverWithLease(t, root, stub, &LeaseProbe{OwnedBySelf: func(int) (bool, error) { return true, nil }})
}

// newResolverWithLease は、リース所有権の判定点を差し替えた Resolver と出力バッファを返します。
func newResolverWithLease(t *testing.T, root string, stub probeStub, lease *LeaseProbe) (*Resolver, *bytes.Buffer) {
	t.Helper()

	var out bytes.Buffer

	cfg := Config{
		Root: root, SharedProject: "gobp-shared", APIBasePort: 8080, MockAuthBase: 2010,
		Realtime: RealtimeBase{
			TableSuffix: "local",
			QueuePrefix: "realtime-local",
			Topic:       "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local",
		},
	}

	return NewResolver(cfg, stub.probe(), lease, &out), &out
}

// writeSlot は、root に .gobp-db-slot を書き出します。
func writeSlot(t *testing.T, root, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(root, ".gobp-db-slot"), []byte(content), filePerm))
}

// assertOwnsNothing は、所有者の居ない worktree に、共有の名前が 1 つも渡らないことを確かめます。
func assertOwnsNothing(t *testing.T, got Values) {
	t.Helper()

	assert.False(t, got.SlotHeld)
	assert.Empty(t, got.DBLocal)
	assert.Empty(t, got.DBTest)
	assert.Empty(t, got.SchemaGenDB)
	assert.Empty(t, got.AppProject)
	assert.Empty(t, got.RealtimeTableSuffix)
	assert.Empty(t, got.RealtimeQueuePrefix)
	assert.Empty(t, got.RealtimeTopic)
}

func TestResolver_Resolve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git-dir と git-common-dir が一致すれば主 checkout とみなす", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got.Git)
		})

		t.Run("相対パスと絶対パスで返っても同一なら主 checkout とみなす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n" + filepath.Join(root, ".git") + "\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got.Git)
		})

		t.Run("git-dir と git-common-dir が食い違えばリンク worktree とみなす", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: "/repo/.git/worktrees/wt1\n/repo/.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitLinkedWorktree, got.Git)
			assert.Equal(t, "--no-recreate", got.InfraNoRecreate)
		})

		t.Run("git 実行ファイルも .git も無ければ判定せず素通りさせる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitUnavailable, got.Git)
			assert.Empty(t, got.SchemaGenDB, "主 checkout の生成用データベースを指させない")
			assert.Empty(t, got.InfraNoRecreate)
		})

		t.Run("git はあるがリポジトリでなければ素通りさせる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: false})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitNoRepository, got.Git)
		})

		t.Run("スロット未取得なら既定の local / test を所有データベースとする", func(t *testing.T) {
			t.Parallel()

			root := filepath.Join(t.TempDir(), "go-boilerplate")
			require.NoError(t, os.Mkdir(root, dirPerm))
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.False(t, got.SlotHeld)
			assert.Equal(t, "local", got.DBLocal)
			assert.Equal(t, "test", got.DBTest)
			assert.Equal(t, "gen_schema", got.SchemaGenDB)
			assert.Equal(t, "gobp-app-go-boilerplate", got.AppProject)
			assert.Equal(t, "http://localhost:2010/default", got.AuthIssuer)
			assert.Equal(t, "local", got.RealtimeTableSuffix, "スロットが無ければ埋め込み env の基底名のまま")
			assert.Equal(t, "realtime-local", got.RealtimeQueuePrefix)
			assert.Equal(t, "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local", got.RealtimeTopic)
		})

		t.Run("スロット未取得のリンク worktree には、主 checkout の名前を 1 つも割り当てない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assertOwnsNothing(t, got)
		})

		t.Run("スロット取得済みならスロットの値を所有データベース・プロジェクトとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.True(t, got.SlotHeld)
			assert.Equal(t, "wt3_local", got.DBLocal)
			assert.Equal(t, "wt3_test", got.DBTest)
			assert.Equal(t, "gen_schema_wt3", got.SchemaGenDB)
			assert.Equal(t, "gobp-wt-3", got.AppProject)
			assert.Equal(t, "http://localhost:2013/default", got.AuthIssuer)
		})

		t.Run("値はスロット番号から導き、スロット定義が並べる DB 名やポートは採用しない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\nDB_NAME_LOCAL=wt9_local\nDB_NAME_TEST=wt9_test\n"+
				"SCHEMA_GEN_DB=gen_schema_wt9\nMOCK_AUTH_HOST_PORT=2019\nSERVE_PROJECT=gobp-wt-9\n")
			r, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.True(t, got.SlotHeld)
			assert.Equal(t, "wt3_local", got.DBLocal)
			assert.Equal(t, "wt3_test", got.DBTest)
			assert.Equal(t, "gen_schema_wt3", got.SchemaGenDB)
			assert.Equal(t, "gobp-wt-3", got.AppProject)
			assert.Equal(t, "http://localhost:2013/default", got.AuthIssuer)
		})

		t.Run("主 checkout でもスロットを保持していれば、その番号の値を所有データベースとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=12\nDB_NAME_LOCAL=wt12_local\nDB_NAME_TEST=wt12_test\n")
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(slot int) (bool, error) { return slot == 12, nil }})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got.Git)
			assert.Equal(t, "wt12_local", got.DBLocal)
			assert.Equal(t, "gen_schema_wt12", got.SchemaGenDB)
			assert.Empty(t, got.InfraNoRecreate)
		})

		t.Run("Realtime の資源名をスロットごとの名前空間へ落とす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "local_wt3", got.RealtimeTableSuffix, "table の suffix だけ区切りが `_`")
			assert.Equal(t, "realtime-local-wt3", got.RealtimeQueuePrefix)
			assert.Equal(t, "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3", got.RealtimeTopic)
		})

		t.Run("スロット番号が壊れたリンク worktree には、何も割り当てない", func(t *testing.T) {
			t.Parallel()

			root := filepath.Join(t.TempDir(), "go-boilerplate")
			require.NoError(t, os.Mkdir(root, dirPerm))
			writeSlot(t, root, "SLOT=abc\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n")
			r, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assertOwnsNothing(t, got)
		})

		t.Run("リースを他 worktree に回収されたリンク worktree には、何も割り当てない", func(t *testing.T) {
			t.Parallel()

			root := filepath.Join(t.TempDir(), "go-boilerplate")
			require.NoError(t, os.Mkdir(root, dirPerm))
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, nil }})

			got, err := r.Resolve(t.Context())
			require.NoError(t, err)
			assertOwnsNothing(t, got)
			assert.Equal(t, "http://localhost:2010/default", got.AuthIssuer)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリなのに git 実行ファイルが無ければ、スロットを保持していても止める", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{lookErr: errGitFailed, hasGitEntry: true})

			_, err := r.Resolve(t.Context())
			require.ErrorIs(t, err, errGitMissing)
		})

		t.Run("リポジトリなのに git が失敗したら判定不能として止める", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			_, err := r.Resolve(t.Context())
			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})

		t.Run("git の出力が想定外の形なら判定不能として止める", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n"})

			_, err := r.Resolve(t.Context())
			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})
	})
}

func TestResolver_RequireOwner(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット定義の無い主 checkout と CI は所有者として素通りさせる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{}))
		})

		t.Run("git も .git も無い場所は素通りさせる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{}))
		})

		t.Run("スロット取得済みのリンク worktree は素通りさせる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{}))
		})

		t.Run("スロット取得済みの主 checkout は素通りさせる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{}))
		})

		t.Run("リポジトリでない場所は、リースの無いスロット定義があっても素通りさせる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirsErr: errGitFailed}, nil)

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{}))
		})

		t.Run("ツールランナー内は、許可があれば、リースを読み取れなくても素通りさせる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{lookErr: errGitFailed, hasGitEntry: true},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new("wt9_local"), AllowNoGit: true}))
		})

		t.Run("末尾に空白のある場所の主 checkout を、リンク worktree と取り違えない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: "/my repo /.git \n/my repo /.git \n"})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new("local")}))
		})

		t.Run("所有する DB 名を渡されたら通す", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new("local"), Role: "local"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリなのに git 実行ファイルが無ければ、スロットを保持していても止める", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{lookErr: errGitFailed, hasGitEntry: true})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errGitMissing)
		})

		t.Run("git があれば、許可があっても所有しない DB 名を通さない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new("wt3_local"), AllowNoGit: true}), errForeignDatabase)
		})

		t.Run("スロットを保持していても、所有しない名前と役割の違う名前は通さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			linked, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.NoError(t, linked.RequireOwner(t.Context(), OwnerCheck{Database: new("wt3_local"), Role: "local"}))
			require.ErrorIs(t, linked.RequireOwner(t.Context(), OwnerCheck{Database: new("wt7_local")}), errForeignDatabase)
			require.ErrorIs(t, linked.RequireOwner(t.Context(), OwnerCheck{Database: new("local")}), errForeignDatabase)
			require.ErrorIs(t, linked.RequireOwner(t.Context(), OwnerCheck{Database: new("wt3_test"), Role: "local"}), errForeignDatabase)
			require.ErrorIs(t, linked.RequireOwner(t.Context(), OwnerCheck{Database: new("gen_schema_wt3"), Role: "test"}), errForeignDatabase)
		})

		t.Run("空白を含む場所のリンク worktree も、スロットが無ければ共有の local を通さない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolverWithLease(t, t.TempDir(), probeStub{dirs: "/my repo/.git/worktrees/wt3\n/my repo/.git\n"}, nil)

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new("local")}), errNoDatabaseOwner)
		})

		t.Run("スロットを保持する主 checkout は、共有の local を通さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new("local"), Role: "local"}), errForeignDatabase)
		})

		t.Run("空の DB 名は、git の無いコンテナの中でも通さない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{Database: new(""), AllowNoGit: true}), errEmptyDatabase)
		})

		t.Run("スロット未取得のリンク worktree は取得方法を案内して失敗させる", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errNoDatabaseOwner)
			assert.Contains(t, out.String(), "所有するデータベースがありません")
			assert.Contains(t, out.String(), "make slot-acquire")
		})

		t.Run("回収済みのスロット定義が残っていても所有者とみなさない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, nil }})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errNoDatabaseOwner)
			assert.Contains(t, out.String(), "回収されている")
		})

		t.Run("リースの判定点が無ければ所有者とみなさない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"}, nil)

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errNoDatabaseOwner)
		})

		t.Run("スロット定義に DB 名が無ければ所有者とみなさない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\n")
			r, out := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errNoDatabaseOwner)
			assert.Contains(t, out.String(), "make slot-acquire")
		})

		t.Run("リポジトリなのに git が失敗したら素通りさせず止める", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errGitLayoutUnreadable)
		})

		t.Run("リースを確認できなければ、未取得の案内ではなくそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errBoom)
		})

		t.Run("回収済みのスロット定義が残る主 checkout は、片付け方を案内して失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, nil }})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errSlotFileMismatch)
			assert.Contains(t, out.String(), `"wt3_local" / "wt3_test"`)
			assert.Contains(t, out.String(), "make slot-free")
		})

		t.Run("test の DB 名だけが残る主 checkout は失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "DB_NAME_TEST=wt3_test\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errSlotFileMismatch)
		})

		t.Run("リースした番号と違う DB 名を指すスロット定義は失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\nDB_NAME_LOCAL=wt9_local\nDB_NAME_TEST=wt3_test\n")
			r, _ := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errSlotFileMismatch)
		})

		t.Run("test の DB 名が欠けたスロット定義は、共有の test へ落とさず失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\nDB_NAME_LOCAL=wt3_local\n")
			r, out := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errSlotFileMismatch)
			assert.Contains(t, out.String(), `"wt3_local" / ""`)
		})

		t.Run("番号だけが残るスロット定義は、主 checkout でも失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errSlotFileMismatch)
		})

		t.Run("make だけが読み取れる書き方の DB 名は、既定値とみなさず失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "DB_NAME_LOCAL := wt3_local\nDB_NAME_TEST := wt3_test\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			require.ErrorIs(t, r.RequireOwner(t.Context(), OwnerCheck{}), errSlotFileMismatch)
		})
	})
}

func TestOwnerCheck_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も指定しない確認を受け付ける", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, OwnerCheck{}.validate())
		})

		t.Run("local と test の役割を受け付ける", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, OwnerCheck{Database: new("x"), Role: "local"}.validate())
			require.NoError(t, OwnerCheck{Database: new("x"), Role: "test"}.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の DB 名を、省略とみなさず断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, OwnerCheck{Database: new("")}.validate(), errEmptyDatabase)
		})

		t.Run("未知の役割を断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, OwnerCheck{Database: new("x"), Role: "prd"}.validate(), errUnknownRole)
		})
	})
}

func TestResolver_requireOwned(t *testing.T) {
	t.Parallel()

	owned := Values{DBLocal: "wt3_local", DBTest: "wt3_test", SchemaGenDB: "gen_schema_wt3"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB 名の指定が無ければ確かめない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			require.NoError(t, r.requireOwned(OwnerCheck{}, owned))
		})

		t.Run("役割の指定が無ければ、所有する 3 つのどれでも通す", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			require.NoError(t, r.requireOwned(OwnerCheck{Database: new("wt3_local")}, owned))
			require.NoError(t, r.requireOwned(OwnerCheck{Database: new("wt3_test")}, owned))
			require.NoError(t, r.requireOwned(OwnerCheck{Database: new("gen_schema_wt3")}, owned))
		})

		t.Run("役割に合う DB を通す", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			require.NoError(t, r.requireOwned(OwnerCheck{Database: new("wt3_local"), Role: "local"}, owned))
			require.NoError(t, r.requireOwned(OwnerCheck{Database: new("wt3_test"), Role: "test"}, owned))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("他の checkout の DB は、使える名前を示して断る", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{})

			require.ErrorIs(t, r.requireOwned(OwnerCheck{Database: new("local")}, owned), errForeignDatabase)
			assert.Contains(t, out.String(), `"local" は、この checkout のものではない`)
			assert.Contains(t, out.String(), "wt3_local")
		})

		t.Run("所有していても、役割の違う DB は断る", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			require.ErrorIs(t, r.requireOwned(OwnerCheck{Database: new("wt3_test"), Role: "local"}, owned), errForeignDatabase)
			require.ErrorIs(t, r.requireOwned(OwnerCheck{Database: new("wt3_local"), Role: "test"}, owned), errForeignDatabase)
		})

		t.Run("所有する名前の後ろに続きがあれば断る", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			require.ErrorIs(t, r.requireOwned(OwnerCheck{Database: new("wt3_local x")}, owned), errForeignDatabase)
		})
	})
}

func TestResolver_makeDatabases(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット定義の DB 名を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{})

			local, test, err := r.makeDatabases()
			require.NoError(t, err)

			assert.Equal(t, "wt3_local", local)
			assert.Equal(t, "wt3_test", test)
		})

		t.Run("スロット定義が無ければ既定の local / test を返す", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			local, test, err := r.makeDatabases()
			require.NoError(t, err)

			assert.Equal(t, "local", local)
			assert.Equal(t, "test", test)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロット定義を読み取れなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, slotFileName), dirPerm))
			r, _ := newResolver(t, root, probeStub{})

			_, _, err := r.makeDatabases()

			require.ErrorContains(t, err, "failed to read .gobp-db-slot")
		})
	})
}

func TestResolver_PrintEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("make が eval できる KEY=VALUE を出力する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.NoError(t, r.PrintEnv(t.Context()))
			assert.Contains(t, out.String(), "DB_LOCAL='wt3_local'\n")
			assert.Contains(t, out.String(), "DB_TEST='wt3_test'\n")
			assert.Contains(t, out.String(), "SCHEMA_GEN_DB='gen_schema_wt3'\n")
			assert.Contains(t, out.String(), "APP_PROJECT='gobp-wt-3'\n")
			assert.Contains(t, out.String(), "AUTH_ISSUER='http://localhost:2013/default'\n")
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE='--no-recreate'\n")
			assert.Contains(t, out.String(), "GOBP_GIT_CONTEXT='linked-worktree'\n")
		})

		t.Run("リースを回収されていれば生成用データベースを空で出力する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, nil }})

			require.NoError(t, r.PrintEnv(t.Context()))
			assert.Contains(t, out.String(), "SCHEMA_GEN_DB=''\n")
		})

		t.Run("単一 checkout では --no-recreate を渡さない", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.PrintEnv(t.Context()))
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE=''\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定不能なら何も出力せず失敗させる", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			require.ErrorIs(t, r.PrintEnv(t.Context()), errGitLayoutUnreadable)
			assert.Empty(t, out.String())
		})

		t.Run("リースを確認できなければ、主 checkout の資源名を出力せず失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			require.ErrorIs(t, r.PrintEnv(t.Context()), errBoom)
			assert.Empty(t, out.String())
		})
	})
}

func TestResolver_PrintValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どのデータベースとプロジェクトを叩くのかを表示する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.NoError(t, r.PrintValues(t.Context()))
			assert.Contains(t, out.String(), "git context       : linked-worktree")
			assert.Contains(t, out.String(), "slot held         : yes")
			assert.Contains(t, out.String(), "DB_LOCAL          : wt3_local")
			assert.Contains(t, out.String(), "APP_PROJECT       : gobp-wt-3")
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE : --no-recreate")
		})

		t.Run("渡さない値は空欄にせず明示する", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.PrintValues(t.Context()))
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE : （起動のときに、ほかの checkout が使用中かを見て決めます）")
			assert.Contains(t, out.String(), "slot held         : no")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定不能なら何も出力せず失敗させる", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			require.ErrorIs(t, r.PrintValues(t.Context()), errGitLayoutUnreadable)
			assert.Empty(t, out.String())
		})
	})
}

func TestResolver_heldSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言されたスロットのリースを保持していればその番号を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			slot, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.True(t, held)
			assert.Equal(t, 3, slot)
		})

		t.Run("リースを保持していなければ保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, nil }})

			_, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("スロット定義が無ければ保持なしとする", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			_, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("スロット番号が数値でなければ壊れた宣言として保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=abc\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			_, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("番号だけで DB 名の無い宣言は、リースを保持していても保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			_, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("リースを持つのが宣言と別のスロットなら保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(slot int) (bool, error) { return slot == 1, nil }})

			_, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("リースの判定点が無ければ保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"}, nil)

			_, held, err := r.heldSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リースを確認できなければ、保持なしとせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			_, _, err := r.heldSlot()

			require.ErrorIs(t, err, errBoom)
		})

		t.Run("スロット定義を読み取れなければ、保持なしとせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, slotFileName), dirPerm))
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			_, _, err := r.heldSlot()

			require.ErrorContains(t, err, "failed to read .gobp-db-slot")
		})
	})
}

func Test_mockAuthIssuer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホスト公開ポートから issuer URL を組み立てる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "http://localhost:2013/default", mockAuthIssuer(2013))
		})
	})
}

func TestNewResolver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("probe を渡さなければホストの git を使う実依存で組み立てる", func(t *testing.T) {
			t.Parallel()

			r := NewResolver(Config{Root: t.TempDir()}, nil, &LeaseProbe{OwnedBySelf: func(int) (bool, error) { return true, nil }}, io.Discard)

			assert.NotNil(t, r.probe.LookGit)
			assert.NotNil(t, r.probe.GitDirs)
			assert.NotNil(t, r.probe.HasGitEntry)
		})
	})
}

func Test_hasGitEntry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("祖先に .git があれば真を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), dirPerm))
			nested := filepath.Join(root, "a", "b")
			require.NoError(t, os.MkdirAll(nested, dirPerm))

			assert.True(t, hasGitEntry(nested))
		})

		t.Run("リンク worktree の .git はファイルでも真を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /repo/.git/worktrees/wt1\n"), filePerm))

			assert.True(t, hasGitEntry(root))
		})

		t.Run("祖先に .git が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			// t.TempDir() は /tmp 配下（git 管理外）なので、根まで遡っても .git は見つからない。
			assert.False(t, hasGitEntry(t.TempDir()))
		})
	})
}

func TestGitContext_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git 不在は git-unavailable を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "git-unavailable", GitUnavailable.String())
		})

		t.Run("非リポジトリは no-repository を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "no-repository", GitNoRepository.String())
		})

		t.Run("主 checkout は main-checkout を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "main-checkout", GitMainCheckout.String())
		})

		t.Run("リンク worktree は linked-worktree を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "linked-worktree", GitLinkedWorktree.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未定義の値は unknown へ落とし、数値を露出させない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "unknown", GitContext(99).String())
		})
	})
}

func TestRenderEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("make が eval できる KEY='VALUE' を 1 行 1 変数で並べる", func(t *testing.T) {
			t.Parallel()

			got := RenderEnv(Values{
				Git:                 GitLinkedWorktree,
				DBLocal:             "wt3_local",
				DBTest:              "wt3_test",
				SchemaGenDB:         "gen_schema_wt3",
				AppProject:          "gobp-wt-3",
				AuthIssuer:          "http://localhost:2013/default",
				InfraNoRecreate:     noRecreateFlag,
				RealtimeTableSuffix: "local_wt3",
				RealtimeQueuePrefix: "realtime-local-wt3",
				RealtimeTopic:       "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3",
			})

			assert.Equal(t, "GOBP_GIT_CONTEXT='linked-worktree'\n"+
				"DB_LOCAL='wt3_local'\n"+
				"DB_TEST='wt3_test'\n"+
				"SCHEMA_GEN_DB='gen_schema_wt3'\n"+
				"APP_PROJECT='gobp-wt-3'\n"+
				"AUTH_ISSUER='http://localhost:2013/default'\n"+
				"INFRA_NO_RECREATE='--no-recreate'\n"+
				"REALTIME_TABLE_SUFFIX='local_wt3'\n"+
				"REALTIME_QUEUE_PREFIX='realtime-local-wt3'\n"+
				"REALTIME_TOPIC='arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3'\n", got)
		})

		t.Run("空の値もキーごと出力し、変数の欠落にしない", func(t *testing.T) {
			t.Parallel()

			got := RenderEnv(Values{Git: GitMainCheckout})

			assert.Contains(t, got, "INFRA_NO_RECREATE=''\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値に含まれる単引用符をエスケープし、eval を壊させない", func(t *testing.T) {
			t.Parallel()

			got := RenderEnv(Values{DBLocal: "it's"})

			assert.Contains(t, got, `DB_LOCAL='it'\''s'`)
		})
	})
}

func TestRenderValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解決済みの値を項目ごとに並べる", func(t *testing.T) {
			t.Parallel()

			got := RenderValues(Values{
				Git:                 GitLinkedWorktree,
				SlotHeld:            true,
				DBLocal:             "wt3_local",
				DBTest:              "wt3_test",
				SchemaGenDB:         "gen_schema_wt3",
				AppProject:          "gobp-wt-3",
				AuthIssuer:          "http://localhost:2013/default",
				InfraNoRecreate:     noRecreateFlag,
				RealtimeTableSuffix: "local_wt3",
				RealtimeQueuePrefix: "realtime-local-wt3",
				RealtimeTopic:       "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3",
			})

			assert.Equal(t, "\n--- この checkout の解決済みの値 ---\n"+
				"git context       : linked-worktree\n"+
				"slot held         : yes\n"+
				"DB_LOCAL          : wt3_local\n"+
				"DB_TEST           : wt3_test\n"+
				"SCHEMA_GEN_DB     : gen_schema_wt3\n"+
				"APP_PROJECT       : gobp-wt-3\n"+
				"AUTH_ISSUER       : http://localhost:2013/default\n"+
				"INFRA_NO_RECREATE : --no-recreate\n"+
				"REALTIME_TABLE    : local_wt3\n"+
				"REALTIME_QUEUE    : realtime-local-wt3\n"+
				"REALTIME_TOPIC    : arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3\n", got)
		})

		t.Run("渡さないフラグは空欄ではなく明示の文言で示す", func(t *testing.T) {
			t.Parallel()

			got := RenderValues(Values{Git: GitMainCheckout})

			assert.Equal(t, "\n--- この checkout の解決済みの値 ---\n"+
				"git context       : main-checkout\n"+
				"slot held         : no\n"+
				"DB_LOCAL          : （なし）\n"+
				"DB_TEST           : （なし）\n"+
				"SCHEMA_GEN_DB     : （なし）\n"+
				"APP_PROJECT       : （なし）\n"+
				"AUTH_ISSUER       : \n"+
				"INFRA_NO_RECREATE : （起動のときに、ほかの checkout が使用中かを見て決めます）\n"+
				"REALTIME_TABLE    : （なし）\n"+
				"REALTIME_QUEUE    : （なし）\n"+
				"REALTIME_TOPIC    : （なし）\n", got)
		})
	})
}

func TestResolver_absDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パスは root 起点の絶対パスへ揃える", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{})

			assert.Equal(t, filepath.Join(root, ".git"), r.absDir(".git"))
		})

		t.Run("絶対パスはそのまま扱う", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			assert.Equal(t, filepath.FromSlash("/repo/.git"), r.absDir(filepath.FromSlash("/repo/.git")))
		})

		t.Run("同じ場所を指す表記揺れを同一の値へ畳む", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{})

			assert.Equal(t, r.absDir(".git"), r.absDir("./a/../.git"))
		})
	})
}

func TestResolver_inspectGit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git 実行ファイルも .git も無ければ GitUnavailable を返し失敗させない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitUnavailable, got)
		})

		t.Run("git が失敗し .git も無ければ GitNoRepository を返し失敗させない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: false})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitNoRepository, got)
		})

		t.Run("git-dir と git-common-dir が一致すれば主 checkout と判定する", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got)
		})

		t.Run("git-dir と git-common-dir が食い違えばリンク worktree と判定する", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitLinkedWorktree, got)
		})

		t.Run("相対と絶対が混ざっても同一箇所なら主 checkout と判定する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n" + filepath.Join(root, ".git") + "\n"})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git 実行ファイルが無いのに .git が在れば、errGitMissing を返す", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed, hasGitEntry: true})

			_, err := r.inspectGit(t.Context())
			require.ErrorIs(t, err, errGitMissing)
		})

		t.Run("git が失敗しても .git があれば素通りさせず失敗させる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			_, err := r.inspectGit(t.Context())
			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})

		t.Run("git の出力が 2 フィールドでなければ失敗させる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n"})

			_, err := r.inspectGit(t.Context())
			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})
	})
}

func TestGitBranch(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("主 checkout を指す GIT_DIR があっても、root のブランチ名を返す", func(t *testing.T) {
			main, linked := newLinkedWorktree(t)
			t.Setenv("GIT_DIR", filepath.Join(main, ".git"))

			assert.Equal(t, "linked", GitBranch(t.Context(), linked))
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
		t.Run("リポジトリでなければ - を返す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			assert.Equal(t, "-", GitBranch(t.Context(), t.TempDir()))
		})
	})
}

func Test_realGitProbe(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("3 つの依存をすべて結線して返す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			p := realGitProbe()

			assert.NotNil(t, p.LookGit)
			assert.NotNil(t, p.GitDirs)
			assert.NotNil(t, p.HasGitEntry)
		})

		t.Run("HasGitEntry は .git の実在を見る実装を指す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			root := t.TempDir()
			p := realGitProbe()

			assert.False(t, p.HasGitEntry(root))
			require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), dirPerm))
			assert.True(t, p.HasGitEntry(root))
		})

		t.Run("主 checkout を指す GIT_DIR があっても、リンク worktree の構成を返す", func(t *testing.T) {
			main, linked := newLinkedWorktree(t)
			t.Setenv("GIT_DIR", filepath.Join(main, ".git"))

			out, err := realGitProbe().GitDirs(t.Context(), linked)
			require.NoError(t, err)

			fields := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			require.Len(t, fields, gitDirsFields)
			assert.NotEqual(t, fields[0], fields[1])
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
		t.Run("GitDirs は非リポジトリでエラーを返す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			_, err := realGitProbe().GitDirs(t.Context(), t.TempDir())
			require.Error(t, err)
		})
	})
}

// newLinkedWorktree は、使い捨てのリポジトリの主 checkout とリンク worktree の場所を返します。
func newLinkedWorktree(t *testing.T) (string, string) {
	t.Helper()

	base := t.TempDir()
	main, linked := filepath.Join(base, "main"), filepath.Join(base, "linked")

	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main", main},
		{
			"-C", main, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false",
			"commit", "--quiet", "--allow-empty", "-m", "init",
		},
		{"-C", main, "worktree", "add", "--quiet", "-b", "linked", linked},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // 引数はテスト内で組み立てた固定値
		cmd.Env = withoutGitRedirects(os.Environ())

		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	return main, linked
}

func Test_withoutGitRedirects(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリを見せる変数だけを除き、渡した環境は変えない", func(t *testing.T) {
			t.Parallel()

			environ := []string{
				"PATH=/bin", "GIT_AUTHOR_NAME=test",
				"GIT_DIR=/other", "GIT_WORK_TREE=/other", "GIT_INDEX_FILE=/other", "GIT_COMMON_DIR=/other",
				"GIT_OBJECT_DIRECTORY=/other", "GIT_NAMESPACE=other", "GIT_PREFIX=other",
			}
			before := slices.Clone(environ)

			got := withoutGitRedirects(environ)

			assert.Equal(t, []string{"PATH=/bin", "GIT_AUTHOR_NAME=test"}, got)
			assert.Equal(t, before, environ)
		})
	})
}

func Test_readSlotFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("KEY=VALUE を読み取る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, "wt3_local", got["DB_NAME_LOCAL"])
			assert.Equal(t, "wt3_test", got["DB_NAME_TEST"])
			assert.Equal(t, "gobp-wt-3", got["SERVE_PROJECT"])
			assert.Equal(t, "2013", got["MOCK_AUTH_HOST_PORT"])
		})

		t.Run("値に含まれる = は最初の 1 つだけで分割する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "AUTH_ISSUER=http://localhost:2013/?a=b\n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, "http://localhost:2013/?a=b", got["AUTH_ISSUER"])
		})

		t.Run("= を含まない行は読み飛ばす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "# comment\n\nSLOT=3\n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Len(t, got, 1)
			assert.Equal(t, "3", got["SLOT"])
		})

		t.Run("ファイルが無ければ空の map を返し、スロット未取得として扱わせる", func(t *testing.T) {
			t.Parallel()

			got, err := readSlotFile(filepath.Join(t.TempDir(), ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Empty(t, got)
			assert.NotNil(t, got)
		})

		t.Run("make と同じく、= の前後の空白を値と名前に含めない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "DB_NAME_LOCAL = wt3_local\n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, map[string]string{"DB_NAME_LOCAL": "wt3_local"}, got)
		})

		t.Run("同じ名前が重なれば、後の行の値を使う", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\nDB_NAME_LOCAL=wt3_local\n SLOT = 4 \n")

			got, err := readSlotFile(filepath.Join(root, ".gobp-db-slot"))
			require.NoError(t, err)

			assert.Equal(t, map[string]string{"SLOT": "4", "DB_NAME_LOCAL": "wt3_local"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るのに読み取れなければ、スロット未取得とせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := readSlotFile(t.TempDir())

			require.ErrorContains(t, err, "failed to read .gobp-db-slot")
		})
	})
}

func Test_slotNumber(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SLOT の番号を返す", func(t *testing.T) {
			t.Parallel()

			n, ok := slotNumber(map[string]string{"SLOT": "3"})

			assert.True(t, ok)
			assert.Equal(t, 3, n)
		})

		t.Run("SLOT が無いか数値でなければ false を返す", func(t *testing.T) {
			t.Parallel()

			_, missing := slotNumber(map[string]string{})
			_, broken := slotNumber(map[string]string{"SLOT": "abc"})

			assert.False(t, missing)
			assert.False(t, broken)
		})
	})
}

func Test_realtimeName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットがあれば区切りとスロット番号を継ぐ", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "local_wt3", realtimeName("local", "3", slotInfixTable))
			assert.Equal(t, "realtime-local-wt3", realtimeName("realtime-local", "3", slotInfixName))
		})

		t.Run("スロットが無ければ基底名のままにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "local", realtimeName("local", "", slotInfixTable),
				"スロット未取得の checkout は埋め込み env の名前をそのまま使う")
		})

		t.Run("基底が空ならスロット番号を継がない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, realtimeName("", "3", slotInfixName),
				"空の topic は env の契約。継ぐと `-wt3` という契約でも名前でもない値になる")
		})
	})
}

func Test_orDefault(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値があればその値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "wt3_local", orDefault("wt3_local", defaultDBLocal))
		})

		t.Run("空なら既定値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, defaultDBLocal, orDefault("", defaultDBLocal))
		})
	})
}

func Test_yesNo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("真は yes を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "yes", yesNo(true))
		})

		t.Run("偽は no を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "no", yesNo(false))
		})
	})
}

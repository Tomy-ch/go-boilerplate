package dbslot

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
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

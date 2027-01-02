package dbslot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func TestResolver_ownedSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言されたスロットのリースを保持していればその番号を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			slot, held, err := r.ownedSlot()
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

			_, held, err := r.ownedSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("スロット定義が無ければ保持なしとする", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			_, held, err := r.ownedSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("スロット番号が数値でなければ壊れた宣言として保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=abc\nDB_NAME_LOCAL=wt3_local\nDB_NAME_TEST=wt3_test\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			_, held, err := r.ownedSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("番号だけで DB 名の無い宣言は、リースを保持していても保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, "SLOT=3\n")
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			_, held, err := r.ownedSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("リースを持つのが宣言と別のスロットなら保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"},
				&LeaseProbe{OwnedBySelf: func(slot int) (bool, error) { return slot == 1, nil }})

			_, held, err := r.ownedSlot()
			require.NoError(t, err)

			assert.False(t, held)
		})

		t.Run("リースの判定点が無ければ保持なしとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, _ := newResolverWithLease(t, root, probeStub{dirs: ".git\n.git\n"}, nil)

			_, held, err := r.ownedSlot()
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

			_, _, err := r.ownedSlot()

			require.ErrorIs(t, err, errBoom)
		})

		t.Run("スロット定義を読み取れなければ、保持なしとせずエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, slotFileName), dirPerm))
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n.git\n"})

			_, _, err := r.ownedSlot()

			require.ErrorContains(t, err, "failed to read .gobp-db-slot")
		})
	})
}

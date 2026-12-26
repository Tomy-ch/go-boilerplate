package transcript

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errGit = xerrors.New("exit status 128")

// clone は、合成のリポジトリです。places は作業場所から rev-parse の答えへの対応です。
type clone struct {
	root, common string
	places       map[string][]string
	worktrees    []string
	calls        []string
}

func Test_newMembership(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も確かめていない状態で作る", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)

			got := newMembership(c.git, c.common)

			assert.Equal(t, c.common, got.commonDir)
			assert.Empty(t, got.joined)
			assert.Empty(t, c.calls)
		})
	})
}

func Test_membership_contains(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主のcheckoutの作業は、いつでも中とする", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			assert.True(t, newMembership(c.git, c.common).contains(c.root, time.Unix(0, 0)))
		})

		t.Run("別のworktreeの作業は、作られた時刻から中とする", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			linked := c.link(t, "linked", 125)
			m := newMembership(c.git, c.common)

			assert.True(t, m.contains(linked, time.Unix(125, 0)))
			assert.False(t, m.contains(linked, time.Unix(124, 0)))
		})

		t.Run("同じ場所は1度だけ確かめ、確かめられなかった場所も繰り返さない", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			m := newMembership(c.git, c.common)

			assert.True(t, m.contains(c.root, time.Unix(100, 0)))
			assert.False(t, m.contains("/removed", time.Unix(100, 0)))

			calls := len(c.calls)

			assert.True(t, m.contains(c.root, time.Unix(101, 0)))
			assert.False(t, m.contains("/removed", time.Unix(101, 0)))
			assert.Len(t, c.calls, calls)
		})
	})
}

func Test_membership_joinedAt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サブディレクトリは、それを含むcheckoutの時刻にする", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			nested := filepath.Join(c.root, "nested")
			c.places[nested] = c.places[c.root]

			got, err := newMembership(c.git, c.common).joinedAt(nested)

			require.NoError(t, err)
			assert.True(t, got.IsZero())
			assert.Equal(t, "-C "+nested+" rev-parse --path-format=absolute --show-toplevel --git-dir --git-common-dir", c.calls[0])
		})

		t.Run("別のworktreeは、作られた時刻を返す", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)

			got, err := newMembership(c.git, c.common).joinedAt(c.link(t, "linked", 125))

			require.NoError(t, err)
			assert.Equal(t, int64(125), got.Unix())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パスはgitに問い合わせずに拒む", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)

			_, err := newMembership(c.git, c.common).joinedAt("worktree")

			require.ErrorIs(t, err, errOutside)
			assert.Empty(t, c.calls)
		})

		t.Run("gitが答えなければ失敗する", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			_, err := newMembership(c.git, c.common).joinedAt("/removed")
			require.ErrorIs(t, err, errGit)
		})

		t.Run("答えの項目が足りなければ拒む", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.places[c.root] = []string{c.root, c.common}
			_, err := newMembership(c.git, c.common).joinedAt(c.root)
			require.ErrorIs(t, err, errOutside)
		})

		t.Run("登録されていない場所は、この clone の置き場を指していても拒む", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			c.places["/forged"] = []string{"/forged", c.common, c.common}
			_, err := newMembership(c.git, c.common).joinedAt("/forged")
			require.ErrorIs(t, err, errOutside)
		})

		t.Run("別のリポジトリの置き場を持つ場所は拒む", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			other := realDir(t)
			c.places[c.root] = []string{c.root, other, other}
			_, err := newMembership(c.git, c.common).joinedAt(c.root)
			require.ErrorIs(t, err, errOutside)
		})

		t.Run("作られた時刻を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			linked := c.link(t, "linked", 125)
			require.NoError(t, os.Remove(filepath.Join(c.common, "worktrees", "linked", "commondir")))
			_, err := newMembership(c.git, c.common).joinedAt(linked)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_membership_registered(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録された場所だけを真にし、一覧は1度だけ求める", func(t *testing.T) {
			t.Parallel()

			c := newClone(t)
			linked := c.link(t, "名前 に空白", 125)
			m := newMembership(c.git, c.common)

			got, err := m.registered(linked)
			require.NoError(t, err)
			assert.True(t, got)

			got, err = m.registered("/forged")
			require.NoError(t, err)
			assert.False(t, got)
			assert.Equal(t, []string{"--git-dir " + c.common + " worktree list --porcelain"}, c.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を得られなければ失敗する", func(t *testing.T) {
			t.Parallel()

			m := newMembership(func(...string) (string, error) { return "", errGit }, "/common")
			_, err := m.registered("/a")
			require.ErrorIs(t, err, errGit)
		})
	})
}

func Test_samePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクをたどった先が同じなら真を返す", func(t *testing.T) {
			t.Parallel()

			dir := realDir(t)
			alias := filepath.Join(realDir(t), "alias")
			require.NoError(t, os.Symlink(dir, alias))

			got, err := samePath(alias, dir)

			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("別の場所なら偽を返す", func(t *testing.T) {
			t.Parallel()

			got, err := samePath(realDir(t), realDir(t))

			require.NoError(t, err)
			assert.False(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どちらかが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			dir := realDir(t)
			_, err := samePath(filepath.Join(dir, "missing"), dir)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func newClone(t *testing.T) *clone {
	t.Helper()

	root := filepath.Join(realDir(t), "worktree")
	common := filepath.Join(root, ".git")
	require.NoError(t, os.MkdirAll(common, 0o700))

	return &clone{root: root, common: common, places: map[string][]string{root: {root, common, common}}, worktrees: []string{root}}
}

// link は、epoch 秒 at に作られた worktree を足し、その場所を返します。
func (c *clone) link(t *testing.T, name string, at int64) string {
	t.Helper()

	top, admin := filepath.Join(filepath.Dir(c.root), name), filepath.Join(c.common, "worktrees", name)
	write(t, filepath.Join(admin, "commondir"), "../..\n")
	require.NoError(t, os.Chtimes(filepath.Join(admin, "commondir"), time.Unix(at, 0), time.Unix(at, 0)))

	c.places[top], c.worktrees = []string{top, admin, c.common}, append(c.worktrees, top)

	return top
}

func (c *clone) git(args ...string) (string, error) {
	c.calls = append(c.calls, strings.Join(args, " "))

	if args[0] == "--git-dir" {
		return "worktree " + strings.Join(c.worktrees, "\nHEAD 0\n\nworktree ") + "\nHEAD 0\n\n", nil
	}

	place, found := c.places[args[1]]
	if !found {
		return "", errGit
	}

	return strings.Join(place, "\n") + "\n", nil
}

package main

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleMigration = migrationsDir + "/000004_create_users"

const (
	// sha256Hello は、文字列 hello の SHA-256。
	sha256Hello = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	// sha256HelloLine は、hello の後に改行を足した文字列の SHA-256。
	sha256HelloLine = "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
)

// migrationTree は、names の up と down を 1 つずつ持つ木を返す。中身は元のパスと同じ文字列。
func migrationTree(t *testing.T, names ...string) string {
	t.Helper()

	contents := map[string]string{}

	for _, name := range names {
		for _, direction := range migrationDirection {
			rel := migrationsDir + "/" + name + "." + direction + ".sql"
			contents[rel] = rel
		}
	}

	return newTree(t, contents)
}

// numberedTree は、サンプルを挟んで番号の飛ぶマイグレーションを持つ木を返す。
func numberedTree(t *testing.T) string {
	t.Helper()

	root := migrationTree(t, "000001_a", "000004_create_users", "000020_b")
	require.NoError(t, os.MkdirAll(filepath.Join(root, setupDir, "replace-module"), 0o750))
	commitTree(t, root)

	return root
}

func Test_planRenumbering(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残る番号を、並びを変えず、up と down を揃えて 1 から詰める", func(t *testing.T) {
			t.Parallel()

			root := migrationTree(t, "000001_a", "000002_b", "000004_create_users", "000020_c", "000030_d")

			got, err := planRenumbering(root)

			require.NoError(t, err)

			moves := map[string]string{}
			for _, item := range got {
				moves[path.Base(item.From)] = path.Base(item.To)
			}

			assert.Equal(t, map[string]string{
				"000020_c.up.sql": "000003_c.up.sql", "000020_c.down.sql": "000003_c.down.sql",
				"000030_d.up.sql": "000004_d.up.sql", "000030_d.down.sql": "000004_d.down.sql",
			}, moves)
		})

		t.Run("動かすファイルの、いまの中身のハッシュを載せる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{
				migrationsDir + "/000002_a.up.sql":   "hello",
				migrationsDir + "/000002_a.down.sql": "hello",
			})

			got, err := planRenumbering(root)

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, sha256Hello, got[0].SHA256)
			assert.Equal(t, sha256Hello, got[1].SHA256)
		})

		t.Run("既に続いた番号なら、何も動かさない", func(t *testing.T) {
			t.Parallel()

			got, err := planRenumbering(migrationTree(t, "000001_a", "000002_b"))

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片方しか無い番号があれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := planRenumbering(newTree(t, map[string]string{migrationsDir + "/000002_a.up.sql": ""}))

			require.ErrorIs(t, err, errMigrationPair)
		})

		t.Run("番号を読み取れない名前があれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := planRenumbering(newTree(t, map[string]string{migrationsDir + "/a.up.sql": ""}))

			require.ErrorIs(t, err, errMigrationName)
		})

		t.Run("動かすファイルを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := migrationTree(t, "000002_a")
			require.NoError(t, os.Chmod(filepath.Join(root, migrationsDir, "000002_a.up.sql"), 0o000))

			_, err := planRenumbering(root)

			require.ErrorIs(t, err, os.ErrPermission)
		})

		t.Run("詰めた名前が撤去するファイルと同じなら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := planRenumbering(migrationTree(t, "000001_a", "000002_b", "000003_c", "000020_create_users"))

			require.ErrorIs(t, err, errMigrationTaken)
		})
	})
}

func Test_keptMigrations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("撤去の宣言に無い SQL だけを、番号の順に返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{
				migrationsDir + "/10_b.up.sql": "",
				migrationsDir + "/9_a.up.sql":  "",
				sampleMigration + ".up.sql":    "",
				migrationsDir + "/README.md":   "",
			})

			got, err := keptMigrations(root)

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, migrationsDir+"/9_a.up.sql", got[0].rel)
			assert.Equal(t, migrationsDir+"/10_b.up.sql", got[1].rel)
		})

		t.Run("置き場が無ければ、空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := keptMigrations(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シンボリックリンクがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := migrationTree(t, "000001_a")
			require.NoError(t, os.Symlink("000001_a.up.sql", filepath.Join(root, migrationsDir, "000002_b.up.sql")))

			_, err := keptMigrations(root)

			require.ErrorIs(t, err, errMigrationType)
		})

		t.Run("置き場がディレクトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := keptMigrations(newTree(t, map[string]string{migrationsDir: ""}))

			require.ErrorContains(t, err, migrationsDir+" を読めません")
		})
	})
}

func Test_parseMigration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号、桁数、向き、番号より後ろの名前に分ける", func(t *testing.T) {
			t.Parallel()

			got, err := parseMigration(migrationsDir + "/000020_add_index.down.sql")

			require.NoError(t, err)
			assert.Equal(t, migration{
				version: 20, digits: 6, direction: "down",
				rel: migrationsDir + "/000020_add_index.down.sql", rest: "_add_index.down.sql",
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("向きが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseMigration(migrationsDir + "/000001_a.sql")

			require.ErrorIs(t, err, errMigrationName)
		})

		t.Run("番号が 0 なら、詰めると次の番号を上書きし得るので失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseMigration(migrationsDir + "/000000_a.up.sql")

			require.ErrorIs(t, err, errMigrationName)
		})

		t.Run("番号が整数に収まらなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseMigration(migrationsDir + "/99999999999999999999_a.up.sql")

			require.ErrorIs(t, err, errMigrationName)
		})
	})
}

func Test_ensurePaired(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの番号も up と down が 1 つずつなら通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, ensurePaired([]migration{
				{version: 1, direction: "down"},
				{version: 1, direction: "up"},
				{version: 3, direction: "up"},
				{version: 3, direction: "down"},
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片方しか無ければ、そのファイルを示して失敗する", func(t *testing.T) {
			t.Parallel()

			err := ensurePaired([]migration{{version: 2, direction: "up", rel: "lonely.up.sql"}})

			require.ErrorIs(t, err, errMigrationPair)
			require.ErrorContains(t, err, "lonely.up.sql")
		})

		t.Run("同じ向きが 2 つなら失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, ensurePaired([]migration{{version: 1, direction: "up"}, {version: 1, direction: "up"}}), errMigrationPair)
		})

		t.Run("同じ番号の組が 2 つあれば失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, ensurePaired([]migration{
				{version: 1, direction: "up"},
				{version: 1, direction: "down"},
				{version: 1, direction: "up"},
				{version: 1, direction: "down"},
			}), errMigrationPair)
		})
	})
}

func Test_renumber(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行き先が次に動かすファイルの元の名前でも、中身を失わない", func(t *testing.T) {
			t.Parallel()

			root := migrationTree(t, "000002_a", "000003_a")
			plan, err := planRenumbering(root)
			require.NoError(t, err)

			require.NoError(t, renumber(root, plan))

			assert.Equal(t, map[string]string{
				migrationsDir + "/000001_a.up.sql":   migrationsDir + "/000002_a.up.sql",
				migrationsDir + "/000001_a.down.sql": migrationsDir + "/000002_a.down.sql",
				migrationsDir + "/000002_a.up.sql":   migrationsDir + "/000003_a.up.sql",
				migrationsDir + "/000002_a.down.sql": migrationsDir + "/000003_a.down.sql",
			}, readTree(t, root))
		})

		t.Run("計画が空なら、木を開かずに終わる", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, renumber(filepath.Join(t.TempDir(), "missing"), nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("木を開けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := renumber(filepath.Join(t.TempDir(), "missing"), []renumbering{{From: "a", To: "b"}})

			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("途中で名前を変えられなければ、そのファイルを示して止まる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"3": "3", "5": "5"})

			err := renumber(root, []renumbering{{From: "3", To: "1"}, {From: "4", To: "2"}, {From: "5", To: "3"}})

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "4 の番号を変えられません")
			assert.Equal(t, map[string]string{"1": "3", "5": "5"}, readTree(t, root))
		})
	})
}

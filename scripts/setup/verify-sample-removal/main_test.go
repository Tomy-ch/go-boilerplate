package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_incompleteError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("過不足を 1 行に 1 件ずつ並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "サンプル削除の検証に失敗しました:\n  - a\n  - b", (&incompleteError{failures: []string{"a", "b"}}).Error())
		})
	})
}

func Test_execute(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("過不足が無ければ 0 を返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			assert.Zero(t, execute(t.Context(), at(removedTree(t)), nil, &stdout, &stderr))
			assert.Contains(t, stdout.String(), "✅ 過不足なく削除・残留なしを確認し")
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("過不足があれば、一覧を書いて 1 を返す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/domain/user/user.go", "package user\n")
			var stderr bytes.Buffer

			assert.Equal(t, 1, execute(t.Context(), at(root), nil, io.Discard, &stderr))
			assert.Equal(t, "❌ サンプル削除の検証に失敗しました:\n  - 未削除の登録パス: internal/domain/user\n", stderr.String())
		})

		t.Run("検証できなければ、理由を書いて 1 を返す", func(t *testing.T) {
			t.Parallel()

			var stderr bytes.Buffer

			assert.Equal(t, 1, execute(t.Context(), func() (string, error) { return "", errGetwd }, nil, io.Discard, &stderr))
			assert.Contains(t, stderr.String(), "❌ 検証エラー: ")
		})
	})
}

func Test_currentRoot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下のディレクトリからでも、リポジトリのルートを返す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)

			got, err := currentRoot(at(filepath.Join(root, "cmd")))

			require.NoError(t, err)
			assert.Equal(t, root, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作業ディレクトリが分からなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := currentRoot(func() (string, error) { return "", errGetwd })

			require.ErrorIs(t, err, errGetwd)
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通ったら、撤去の記録と自分だけを消す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)

			require.NoError(t, run(t.Context(), root, output, nil, io.Discard))

			assert.NoFileExists(t, filepath.Join(root, snapshotFile))
			assert.NoDirExists(t, filepath.Join(root, selfDir))
			assert.FileExists(t, filepath.Join(root, "internal/app.go"))
		})

		t.Run("番号を詰めたファイルの元の名前は、登録外の削除とみなさない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run(t.Context(), renumberedTree(t), output, nil, io.Discard))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号を詰めたファイルの中身が違えば、記録と自分を残す", func(t *testing.T) {
			t.Parallel()

			root := renumberedTree(t)
			writeFile(t, root, "database/migrations/000001_a.up.sql", "changed")
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{
				"番号を詰めたファイルが無いか、中身が違います: database/migrations/000002_a.up.sql -> database/migrations/000001_a.up.sql",
			}, incomplete.failures)
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})

		t.Run("過不足があれば、記録と自分を残す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "internal/app.go")))
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{"登録外の削除を検出: internal/app.go"}, incomplete.failures)
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})

		t.Run("引数を渡されたら、何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)

			require.ErrorIs(t, run(t.Context(), root, output, []string{"--dry-run"}, io.Discard), errArguments)

			assert.FileExists(t, filepath.Join(root, snapshotFile))
		})

		t.Run("後片付けに失敗したら、成功の文を出さない", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := removedTree(t)
			locked := filepath.Join(root, "scripts/setup")
			lock(t, locked, 0o500)

			var out bytes.Buffer

			require.ErrorIs(t, run(t.Context(), root, output, nil, &out), os.ErrPermission)

			assert.NotContains(t, out.String(), "✅")
		})

		t.Run("撤去の記録が無ければ失敗し、自分を残す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, snapshotFile)))

			require.ErrorIs(t, run(t.Context(), root, output, nil, io.Discard), errNoSnapshot)

			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})
	})
}

func Test_collect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("それぞれの検査の材料を集める", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "cmd/job.go", "package cmd\n// UserCount\n")
			writeFile(t, root, "cmd/job_test.go", "// usercount\n")
			writeFile(t, root, "cmd/job.gen.go", "// usercount\n")

			got, err := collect(t.Context(), root, output)

			require.NoError(t, err)
			assert.Equal(t, []string{"internal/domain/user"}, got.registered)
			assert.False(t, got.exists("internal/domain/user"))
			assert.True(t, got.exists("internal/app.go"))
			assert.Contains(t, got.gitStatus, " D internal/domain/user/user.go\n")
			assert.Contains(t, got.makeHelp, "make serve")
			assert.Equal(t, "cmd/job.go:2:// UserCount\n", got.dangling)
			assert.Equal(t, []string{"openapi/components/schemas/Health.yaml"}, got.components)
			assert.True(t, got.reachable["openapi/components/schemas/Health.yaml"])
		})

		t.Run("親がファイルに替わったパスは、消えたとする", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/domain", "")

			got, err := collect(t.Context(), root, output)

			require.NoError(t, err)
			assert.False(t, got.exists("internal/domain/user"))
		})

		t.Run("有無を確かめられないパスは、残っているとする", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := removedTree(t)
			locked := filepath.Join(root, "internal/domain")
			require.NoError(t, os.Mkdir(locked, 0o750))
			lock(t, locked, 0o000)

			got, err := collect(t.Context(), root, output)

			require.NoError(t, err)
			assert.True(t, got.exists("internal/domain/user"))
		})

		t.Run("撤去したサンプルの名前を、1 つずつ残留として拾う", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/names.go", "usercount\nuserpurge\nproductimagegc\nwithdrawalarchive\nuser_roles\nprefecture\ninquiry\n")

			got, err := collect(t.Context(), root, output)

			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/names.go:1:usercount",
				"internal/names.go:2:userpurge",
				"internal/names.go:3:productimagegc",
				"internal/names.go:4:withdrawalarchive",
				"internal/names.go:5:user_roles",
				"internal/names.go:6:prefecture",
				"internal/names.go:7:inquiry",
			}, strings.Split(strings.TrimSuffix(got.dangling, "\n"), "\n"))
		})

		t.Run("生成物と、Go でないファイルと、走査の外は拾わない", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/a.gen.go", "// usercount\n")
			writeFile(t, root, "internal/README.md", "usercount\n")
			writeFile(t, root, "pkg/a.go", "// usercount\n")

			got, err := collect(t.Context(), root, output)

			require.NoError(t, err)
			assert.Empty(t, got.dangling)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git の状態を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, ".git")))
			writeFile(t, root, ".git", "gitdir: missing\n")

			_, err := collect(t.Context(), root, output)

			require.ErrorContains(t, err, "git status --porcelain に失敗しました")
		})

		t.Run("git の状態を取れなければ、残留を探さずに失敗する", func(t *testing.T) {
			t.Parallel()

			var started []string

			_, err := collect(t.Context(), removedTree(t), func(_ context.Context, _, name string, _ ...string) (string, error) {
				started = append(started, name)
				if name == "git" {
					return "", exec.ErrNotFound
				}

				return "", nil
			})

			require.ErrorIs(t, err, exec.ErrNotFound)
			assert.Equal(t, []string{"git"}, started)
		})

		t.Run("残留の検索を始められなければ失敗する", func(t *testing.T) {
			t.Parallel()

			var started []string

			_, err := collect(t.Context(), removedTree(t), func(_ context.Context, _, name string, _ ...string) (string, error) {
				started = append(started, name)
				if name == "bash" {
					return "", exec.ErrNotFound
				}

				return "", nil
			})

			require.ErrorIs(t, err, exec.ErrNotFound)
			assert.Equal(t, []string{"git", "bash"}, started)
		})

		t.Run("仕様を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, openapiEntrypoint)))
			require.NoError(t, os.Mkdir(filepath.Join(root, openapiEntrypoint), 0o750))

			_, err := collect(t.Context(), root, output)

			require.ErrorContains(t, err, openapiEntrypoint+" を読めません")
		})
	})
}

func Test_readSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録のパスを返す", func(t *testing.T) {
			t.Parallel()

			got, err := readSnapshot(removedTree(t))

			require.NoError(t, err)
			assert.Equal(t, record{RegisteredPaths: []string{"internal/domain/user"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録が無ければ、撤去していないことが分かる文を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readSnapshot(t.TempDir())

			require.ErrorIs(t, err, errNoSnapshot)
		})

		t.Run("記録を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, snapshotFile+"/a", "")

			_, err := readSnapshot(root)

			require.ErrorContains(t, err, "を読めません")
		})
	})
}

func Test_isUnchanged(t *testing.T) {
	t.Parallel()

	moved := renumbering{From: migrationsDir + "/000002_a.up.sql", To: migrationsDir + "/000001_a.up.sql"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元の commit の中身と同じなら真", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isUnchanged(t.Context(), renumberedTree(t), output, moved))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身が違えば偽", func(t *testing.T) {
			t.Parallel()

			root := renumberedTree(t)
			writeFile(t, root, moved.To, "changed")

			assert.False(t, isUnchanged(t.Context(), root, output, moved))
		})

		t.Run("先のファイルが無ければ偽", func(t *testing.T) {
			t.Parallel()

			root := renumberedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, moved.To)))

			assert.False(t, isUnchanged(t.Context(), root, output, moved))
		})

		t.Run("元のファイルが commit に無ければ偽", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isUnchanged(t.Context(), renumberedTree(t), output, renumbering{From: "missing", To: moved.To}))
		})
	})
}

func Test_listMigrations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場に在る名前を返す", func(t *testing.T) {
			t.Parallel()

			got, err := listMigrations(renumberedTree(t))

			require.NoError(t, err)
			assert.Equal(t, []string{"000001_a.down.sql", "000001_a.up.sql"}, got)
		})

		t.Run("置き場が無ければ、空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := listMigrations(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場がディレクトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, migrationsDir, "")

			_, err := listMigrations(root)

			require.ErrorContains(t, err, migrationsDir+" を読めません")
		})
	})
}

func Test_readMakeHelp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を返す", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, readMakeHelp(t.Context(), removedTree(t), output), "make serve")
		})

		t.Run("途中で失敗しても、そこまでの標準出力を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "makefile", "help:\n\t@echo 'make serve'\n\t@exit 1\n")

			assert.Contains(t, readMakeHelp(t.Context(), root, output), "make serve")
		})
	})
}

func Test_output(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力だけを返す", func(t *testing.T) {
			t.Parallel()

			got, err := output(t.Context(), t.TempDir(), "bash", "-c", "echo out; echo err >&2")

			require.NoError(t, err)
			assert.Equal(t, "out\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したら、標準エラーを添える", func(t *testing.T) {
			t.Parallel()

			got, err := output(t.Context(), t.TempDir(), "bash", "-c", "echo out; echo why >&2; exit 3")

			var exit *exec.ExitError

			require.ErrorAs(t, err, &exit)
			assert.Equal(t, 3, exit.ExitCode())
			require.ErrorContains(t, err, "why")
			assert.Equal(t, "out\n", got)
		})
	})
}

func Test_withoutGitVariables(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリを見させる変数だけを外す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{"PATH=/bin", "GIT_CONFIG_GLOBAL=/g", "GIT_DIRTY=1"},
				withoutGitVariables([]string{"GIT_DIR=/x", "PATH=/bin", "GIT_INDEX_FILE=y", "GIT_CONFIG_GLOBAL=/g", "GIT_DIRTY=1"}),
			)
		})
	})
}

func Test_listComponents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下の階層まで、YAML だけを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, componentsDir+"/a.yaml", "")
			writeFile(t, root, componentsDir+"/b/c.yml", "")
			writeFile(t, root, componentsDir+"/README.md", "")

			got, err := listComponents(root)

			require.NoError(t, err)
			assert.Equal(t, []string{componentsDir + "/a.yaml", componentsDir + "/b/c.yml"}, got)
		})

		t.Run("置き場が無ければ、空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := listComponents(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない階層があれば失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			writeFile(t, root, componentsDir+"/b/c.yml", "")
			locked := filepath.Join(root, componentsDir, "b")
			lock(t, locked, 0o000)

			_, err := listComponents(root)

			require.ErrorIs(t, err, os.ErrPermission)
		})
	})
}

func Test_readRefs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルの参照を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "a.yaml", "$ref: ./b.yaml")

			got, err := readRefs(root, "a.yaml")

			require.NoError(t, err)
			assert.Equal(t, []string{"./b.yaml"}, got)
		})

		t.Run("リポジトリの外を指す参照も読む", func(t *testing.T) {
			t.Parallel()

			parent := t.TempDir()
			writeFile(t, parent, "shared.yaml", "$ref: ./b.yaml")

			got, err := readRefs(filepath.Join(parent, "repository"), "../shared.yaml")

			require.NoError(t, err)
			assert.Equal(t, []string{"./b.yaml"}, got)
		})

		t.Run("リンクは、リンク先を読む", func(t *testing.T) {
			t.Parallel()

			parent := t.TempDir()
			root := filepath.Join(parent, "repository")
			writeFile(t, parent, "shared.yaml", "$ref: ./b.yaml")
			require.NoError(t, os.Mkdir(root, 0o750))
			require.NoError(t, os.Symlink("../shared.yaml", filepath.Join(root, "a.yaml")))

			got, err := readRefs(root, "a.yaml")

			require.NoError(t, err)
			assert.Equal(t, []string{"./b.yaml"}, got)
		})

		t.Run("ファイルが無ければ、参照も無い", func(t *testing.T) {
			t.Parallel()

			got, err := readRefs(t.TempDir(), "a.yaml")

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readRefs(t.TempDir(), ".")

			require.Error(t, err)
		})
	})
}

func Test_selfDestruct(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("撤去の記録と、自分のディレクトリを中身ごと消す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, selfDir+"/sub/a.go", "")

			require.NoError(t, selfDestruct(root))

			assert.NoFileExists(t, filepath.Join(root, snapshotFile))
			assert.NoDirExists(t, filepath.Join(root, selfDir))
			assert.DirExists(t, filepath.Join(root, "scripts/setup"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消せなければ失敗し、記録と道具を残す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := removedTree(t)
			locked := filepath.Join(root, "scripts/setup")
			lock(t, locked, 0o500)

			err := selfDestruct(root)

			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, snapshotFile+" を消せません")
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})
	})
}

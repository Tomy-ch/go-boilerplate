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

		t.Run("撤去の結果を commit した後でも通る", func(t *testing.T) {
			t.Parallel()

			root := renumberedTree(t)
			git(t, root, "add", "-A")
			git(t, root, "commit", "-q", "-m", "removal")

			require.NoError(t, run(t.Context(), root, output, nil, io.Discard))
		})

		t.Run("撤去の前から無かったパスは、件数を出して通す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeRecord(t, root, `,"missingBefore":["internal/app.go"]`)
			require.NoError(t, os.Remove(filepath.Join(root, "internal/app.go")))
			var out bytes.Buffer

			require.NoError(t, run(t.Context(), root, output, nil, &out))

			assert.Contains(t, out.String(), "撤去を始める前から無かった 1 件のパス")
		})

		t.Run("index から外しただけのファイルは、削除とみなさない", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			git(t, root, "rm", "-q", "--cached", "internal/app.go")

			require.NoError(t, run(t.Context(), root, output, nil, io.Discard))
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
			writeFile(t, root, "database/migrations/000001_索引 追加.up.sql", "changed")
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{
				"番号を詰めたファイルが無いか、中身が違います: database/migrations/000002_索引 追加.up.sql -> database/migrations/000001_索引 追加.up.sql",
			}, incomplete.failures)
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})

		t.Run("登録外の削除を commit した後でも見つける", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "internal/app.go")))
			git(t, root, "add", "-A")
			git(t, root, "commit", "-q", "-m", "removal")
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{"登録外の削除を検出: internal/app.go", ownDeletionNote}, incomplete.failures)
		})

		t.Run("撤去の前にステージ済みだったファイルの消失を、commit した後でも見つける", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeRecord(t, root, `,"addedBefore":["internal/new.go"]`)
			git(t, root, "add", "-A")
			git(t, root, "commit", "-q", "-m", "removal")
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{"登録外の削除を検出: internal/new.go", ownDeletionNote}, incomplete.failures)
		})

		t.Run("同じ名前のフォルダに替わったファイルも、削除とみなす", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "internal/app.go")))
			writeFile(t, root, "internal/app.go/a.txt", "")
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{"登録外の削除を検出: internal/app.go", ownDeletionNote}, incomplete.failures)
		})

		t.Run("過不足があれば、記録と自分を残す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "internal/app.go")))
			var incomplete *incompleteError

			require.ErrorAs(t, run(t.Context(), root, output, nil, io.Discard), &incomplete)

			assert.Equal(t, []string{"登録外の削除を検出: internal/app.go", ownDeletionNote}, incomplete.failures)
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})

		t.Run("残留も make help の失敗も、直せば検証だけを走らせ直せる", func(t *testing.T) {
			t.Parallel()

			for rel, contents := range map[string][2]string{
				"internal/left.go": {"package internal // usercount\n", "package internal\n"},
				"makefile":         {"help:\n\t@echo 'make serve'\n\t@exit 1\n", "help:\n\t@echo 'make serve'\n"},
			} {
				root := removedTree(t)
				writeFile(t, root, rel, contents[0])

				require.Error(t, run(t.Context(), root, output, nil, io.Discard), rel)
				assert.FileExists(t, filepath.Join(root, snapshotFile))
				assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))

				writeFile(t, root, rel, contents[1])

				require.NoError(t, run(t.Context(), root, output, nil, io.Discard), rel)
				assert.NoFileExists(t, filepath.Join(root, snapshotFile))
			}
		})

		t.Run("引数を渡されたら、何も消さずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)

			require.ErrorIs(t, run(t.Context(), root, output, []string{"--dry-run"}, io.Discard), errArguments)

			assert.FileExists(t, filepath.Join(root, snapshotFile))
		})

		t.Run("後片付けの途中で失敗しても、道具を Git で戻せば走らせ直せる", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := removedTree(t)
			locked := filepath.Join(root, selfDir, "locked")
			writeFile(t, locked, "a.go", "")
			tool, err := os.OpenRoot(filepath.Join(root, selfDir))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tool.Close()) })
			require.NoError(t, tool.Chmod("locked", 0o500))
			t.Cleanup(func() { _ = tool.Chmod("locked", 0o700) })

			require.ErrorIs(t, run(t.Context(), root, output, nil, io.Discard), os.ErrPermission)
			require.NoError(t, tool.Chmod("locked", 0o700))
			git(t, root, "restore", selfDir)
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))

			require.NoError(t, run(t.Context(), root, output, nil, io.Discard))
			assert.NoDirExists(t, filepath.Join(root, selfDir))
			assert.NoFileExists(t, filepath.Join(root, snapshotFile))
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
			assert.Equal(t, []string{"internal/domain/user/user.go"}, got.deleted)
			assert.Contains(t, got.makeHelp, "make serve")
			assert.Equal(t, []string{"cmd/job.go:2:// UserCount"}, got.dangling)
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git の状態を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, ".git")))
			writeFile(t, root, ".git", "gitdir: missing\n")

			_, err := collect(t.Context(), root, output)

			require.ErrorContains(t, err, "git merge-base --is-ancestor")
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

		t.Run("残留を探せなければ、make を動かさずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, "cmd")))

			var started []string

			_, err := collect(t.Context(), root, func(_ context.Context, _, name string, _ ...string) (string, error) {
				started = append(started, name)

				return "", nil
			})

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.Equal(t, []string{"git", "git"}, started)
		})

		t.Run("make help が失敗したら失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "makefile", "help:\n\t@echo 'make serve'\n\t@exit 1\n")

			_, err := collect(t.Context(), root, output)

			require.ErrorContains(t, err, "make help に失敗しました")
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

func Test_pathExists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るパスだけを真とし、リンク先の無いリンクも在るとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "a", "")
			require.NoError(t, os.Symlink("missing", filepath.Join(root, "link")))

			assert.True(t, pathExists(root, "a"))
			assert.True(t, pathExists(root, "link"))
			assert.False(t, pathExists(root, "b"))
			assert.False(t, pathExists(root, "a/b"))
		})

		t.Run("有無を確かめられないパスは、在るとする", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			writeFile(t, root, "locked/a", "")
			lock(t, filepath.Join(root, "locked"), 0o000)

			assert.True(t, pathExists(root, "locked/b"))
		})
	})
}

func Test_isFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フォルダ以外で在るパスだけを真とする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "dir/a", "")
			require.NoError(t, os.Symlink("dir", filepath.Join(root, "link")))

			assert.True(t, isFile(root, "dir/a"))
			assert.True(t, isFile(root, "link"))
			assert.False(t, isFile(root, "dir"))
			assert.False(t, isFile(root, "missing"))
		})

		t.Run("有無を確かめられないパスは、在るとする", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := t.TempDir()
			writeFile(t, root, "dir/a", "")
			lock(t, filepath.Join(root, "dir"), 0o000)

			assert.True(t, isFile(root, "dir/a"))
		})
	})
}

func Test_readDeletions(t *testing.T) {
	t.Parallel()

	head := func(t *testing.T, root string) string {
		t.Helper()

		base, err := output(t.Context(), root, "git", "rev-parse", "HEAD")
		require.NoError(t, err)

		return strings.TrimSpace(base)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		want := []string{"internal/app.go", "internal/domain/user/user.go"}

		t.Run("commit していない削除を返す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "internal/app.go")))

			got, err := readDeletions(t.Context(), root, output, head(t, root))

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})

		t.Run("ステージした削除を返す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			git(t, root, "rm", "-q", "internal/app.go")

			got, err := readDeletions(t.Context(), root, output, head(t, root))

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})

		t.Run("別々に commit した削除を、まとめて返す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			base := head(t, root)
			git(t, root, "commit", "-q", "-m", "removal", "--", "internal/domain")
			git(t, root, "rm", "-q", "internal/app.go")
			git(t, root, "commit", "-q", "-m", "mistake", "--", "internal/app.go")

			got, err := readDeletions(t.Context(), root, output, base)

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})

		t.Run("中身の同じファイルへ移っていても、元の名前を返す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			git(t, root, "mv", "internal/app.go", "internal/索引 追加.go")

			got, err := readDeletions(t.Context(), root, output, head(t, root))

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録した commit が無ければ、浅い clone の可能性を示して失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readDeletions(t.Context(), removedTree(t), output, strings.Repeat("0", 40))

			require.ErrorContains(t, err, "浅い clone の可能性があります")
		})

		t.Run("記録した commit が、いまの HEAD の祖先でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			base := head(t, root)
			git(t, root, "commit", "-q", "--amend", "-m", "rewritten")

			_, err := readDeletions(t.Context(), root, output, base)

			require.ErrorContains(t, err, "いまの履歴に確かめられません")
		})

		t.Run("差分を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readDeletions(t.Context(), t.TempDir(), func(_ context.Context, _, _ string, args ...string) (string, error) {
				if args[0] == "diff" {
					return "", exec.ErrNotFound
				}

				return "", nil
			}, strings.Repeat("0", 40))

			require.ErrorIs(t, err, exec.ErrNotFound)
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
			assert.Equal(t, []string{"internal/domain/user"}, got.RegisteredPaths)
			assert.Regexp(t, commitHash, got.BaseCommit)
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

func Test_digest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身の SHA-256 を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "a.sql", "hello")

			assert.Equal(t, sha256Hello, digest(root, "a.sql"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めなければ、空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, digest(t.TempDir(), "a.sql"))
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
			assert.Equal(t, []string{"000001_索引 追加.down.sql", "000001_索引 追加.up.sql"}, got)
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

func Test_withoutInherited(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリを見させる変数と、make の動きを替える変数だけを外す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{"PATH=/bin", "GIT_CONFIG_GLOBAL=/g", "GIT_DIRTY=1"},
				withoutInherited([]string{
					"GIT_DIR=/x", "PATH=/bin", "MAKEFILES=/m", "MAKEFLAGS=n", "GIT_INDEX_FILE=y",
					"MAKELEVEL=1", "GIT_CONFIG_GLOBAL=/g", "GIT_DIRTY=1",
				}),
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

func Test_readMakeHelp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を返す", func(t *testing.T) {
			t.Parallel()

			got, err := readMakeHelp(t.Context(), removedTree(t), output)

			require.NoError(t, err)
			assert.Contains(t, got, "make serve")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0 以外で終わったら、途中までの出力があっても失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "makefile", "help:\n\t@echo 'make serve'\n\t@exit 1\n")

			got, err := readMakeHelp(t.Context(), root, output)

			var exit *exec.ExitError

			require.ErrorAs(t, err, &exit)
			assert.Empty(t, got)
		})

		t.Run("0 で終わっても、出力が空白だけなら失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "makefile", "help:\n\t@echo ' '\n")

			_, err := readMakeHelp(t.Context(), root, output)

			require.ErrorIs(t, err, errEmptyHelp)
		})
	})
}

func Test_readModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("go.mod のモジュール名を返す", func(t *testing.T) {
			t.Parallel()

			got, err := readModule(removedTree(t))

			require.NoError(t, err)
			assert.Equal(t, "example", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("go.mod が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readModule(t.TempDir())

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_searchResidues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("internal と cmd の Go のソースから、残留を集める", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/a/a.go", "package a\n\n// usercount\n")
			writeFile(t, root, "cmd/b.go", "// usercount\n")

			got, err := searchResidues(root, "example", []string{"usercount"})

			require.NoError(t, err)
			assert.Equal(t, []string{"internal/a/a.go:3:// usercount", "cmd/b.go:1:// usercount"}, got)
		})

		t.Run("モジュール名が探す語を含んでも、自分の import のモジュール名には当てない", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/a.go", "\"example.org/cart-api/pkg/a\"\n\"example.org/cart-api/internal/usecase/cart\"\n")

			got, err := searchResidues(root, "example.org/cart-api", []string{"cart"})

			require.NoError(t, err)
			assert.Equal(t, []string{`internal/a.go:2:"internal/usecase/cart"`}, got)
		})

		t.Run("生成物と、テストと、Go でないファイルと、リンクと、走査の外は拾わない", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			writeFile(t, root, "internal/a.gen.go", "// usercount\n")
			writeFile(t, root, "internal/a_test.go", "// usercount\n")
			writeFile(t, root, "internal/README.md", "usercount\n")
			writeFile(t, root, "pkg/a.go", "// usercount\n")
			require.NoError(t, os.Symlink("../pkg/a.go", filepath.Join(root, "internal/link.go")))

			got, err := searchResidues(root, "example", []string{"usercount"})

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("探す置き場が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := searchResidues(t.TempDir(), "example", []string{"usercount"})

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "残留を探せません")
		})

		t.Run("読めないファイルか階層があれば失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			file := removedTree(t)
			require.NoError(t, os.Chmod(filepath.Join(file, "internal/app.go"), 0))

			_, err := searchResidues(file, "example", []string{"usercount"})
			require.ErrorIs(t, err, os.ErrPermission)

			dir := removedTree(t)
			writeFile(t, dir, "internal/a/a.go", "package a\n")
			lock(t, filepath.Join(dir, "internal/a"), 0o000)

			_, err = searchResidues(dir, "example", []string{"usercount"})
			require.ErrorIs(t, err, os.ErrPermission)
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
			assert.NoDirExists(t, filepath.Join(root, selfDir+retiredSuffix))
			assert.DirExists(t, filepath.Join(root, "scripts/setup"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("道具を動かせなければ、記録と道具をそのまま残す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := removedTree(t)
			lock(t, filepath.Join(root, "scripts/setup"), 0o500)

			err := selfDestruct(root)

			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, selfDir+" を消せません")
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.FileExists(t, filepath.Join(root, selfDir, "main.go"))
		})

		t.Run("道具の中身を消せなければ、記録を残し、道具を元の名前へ戻す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := removedTree(t)
			tool, err := os.OpenRoot(filepath.Join(root, selfDir))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tool.Close()) })

			require.NoError(t, tool.Mkdir("locked", 0o700))
			require.NoError(t, tool.WriteFile("locked/a.go", nil, 0o600))
			require.NoError(t, tool.Chmod("locked", 0o500))
			t.Cleanup(func() { require.NoError(t, tool.Chmod("locked", 0o700)) })

			err = selfDestruct(root)

			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, "検証を走らせ直せます")
			assert.FileExists(t, filepath.Join(root, snapshotFile))
			assert.DirExists(t, filepath.Join(root, selfDir))
			assert.NoDirExists(t, filepath.Join(root, selfDir+retiredSuffix))
		})

		t.Run("記録だけを消せなければ、手で消すように示す", func(t *testing.T) {
			t.Parallel()

			root := removedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, snapshotFile)))
			writeFile(t, root, snapshotFile+"/a", "")

			require.ErrorContains(t, selfDestruct(root), snapshotFile+" を消せません（検証は通ったので、手で消してください）")
			assert.NoDirExists(t, filepath.Join(root, selfDir))
		})
	})
}

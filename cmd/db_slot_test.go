package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/cli/dbslot"
)

func executeQuietly(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	return cmd.ExecuteContext(t.Context())
}

// requireAccepted は、makefile が渡す引数の並びを、登録されたサブコマンドが受け付けることを確かめます。
func requireAccepted(t *testing.T, name string, args ...string) {
	t.Helper()

	cmd, rest, err := newDBSlotCommand().Find(append([]string{name}, args...))
	require.NoError(t, err)
	require.Equal(t, name, cmd.Name())
	require.NoError(t, cmd.ParseFlags(rest))
	require.NoError(t, cmd.ValidateArgs(cmd.Flags().Args()))
}

// enterLeasedCheckout は、使い捨ての台帳でスロット 1 を保持する checkout へ移り、偽の docker の記録の場所を返します。
func enterLeasedCheckout(t *testing.T) (*dbslot.Registry, string) {
	t.Helper()

	poolDir, bin := t.TempDir(), t.TempDir()
	calls := filepath.Join(bin, "calls")
	docker := "#!/bin/sh\necho \"$COMPOSE_PROJECT_NAME $*\" >> '" + calls + "'\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o700)) //nolint:gosec // 起動するスタブなので実行権限が要る
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOBP_DB_POOL_DIR", poolDir)
	t.Setenv("GOBP_DB_POOL_TTL", "3600")
	t.Chdir(t.TempDir())
	root, err := os.Getwd()
	require.NoError(t, err)

	registry := dbslot.NewRegistry(poolDir, root, "b", time.Hour, 1, nil)
	taken, err := registry.TryAcquireFresh(1)
	require.NoError(t, err)
	require.True(t, taken)
	require.NoError(t, registry.WriteMeta(1))
	require.NoError(t, os.WriteFile(".gobp-db-slot", []byte("SLOT=1\nDB_NAME_LOCAL=wt1_local\nDB_NAME_TEST=wt1_test\n"), 0o600))

	return registry, calls
}

// captureStdout は、このプロセスの標準出力を一時ファイルへ向け、その場所を返します。
func captureStdout(t *testing.T) string {
	t.Helper()

	file, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)

	original := os.Stdout
	os.Stdout = file
	t.Cleanup(func() {
		os.Stdout = original
		_ = file.Close()
	})

	return file.Name()
}

func readCalls(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path) //nolint:gosec // テストが作った一時ファイル
	require.NoError(t, err)

	return string(content)
}

func Test_newDBSlotCommand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("makefile が呼ぶサブコマンドとフラグを、すべて受け付ける", func(t *testing.T) {
			t.Parallel()

			requireAccepted(t, "acquire")
			requireAccepted(t, "release")
			requireAccepted(t, "release", "--remove-images")
			requireAccepted(t, "stop")
			requireAccepted(t, "heartbeat")
			requireAccepted(t, "status")
			requireAccepted(t, "env")
			requireAccepted(t, "infra-flag")
			requireAccepted(t, "with-schema-gen", "--", "make", "gen-query-locked")
			requireAccepted(t, "require-schema-gen")
			requireAccepted(t, "require-owner")
			requireAccepted(t, "require-owner", "--db", "wt3_local")
			requireAccepted(t, "require-owner", "--db", "wt3_local", "--role", "local")
			requireAccepted(t, "require-owner", "--db", "wt3_local", "--allow-no-git")
		})
	})
}

func Test_newDBSlotReleaseCommand(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("既定では、イメージを残して app を停止し、リースを解放する", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)

			require.NoError(t, executeQuietly(t, newDBSlotReleaseCommand()))

			assert.Equal(t, "gobp-wt-1 compose --profile development -f docker-compose.yaml down\n", readCalls(t, calls))
			assert.False(t, registry.Exists(1))
		})

		t.Run("--remove-images なら、ビルドしたイメージも消す", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)

			require.NoError(t, executeQuietly(t, newDBSlotReleaseCommand(), "--remove-images"))

			assert.Equal(t, "gobp-wt-1 compose --profile development -f docker-compose.yaml down --rmi local\n", readCalls(t, calls))
			assert.False(t, registry.Exists(1))
		})
	})
}

func Test_newDBSlotInfraFlagCommand(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("自分のほかに使っている checkout が無ければ、標準出力は空行だけになる", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			enterLeasedCheckout(t)
			stdout := captureStdout(t)

			require.NoError(t, executeQuietly(t, newDBSlotInfraFlagCommand()))

			assert.Equal(t, "\n", readCalls(t, stdout))
		})

		t.Run("ほかの checkout のリースがあれば、標準出力は --no-recreate だけになる", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			enterLeasedCheckout(t)
			other := dbslot.NewRegistry(os.Getenv("GOBP_DB_POOL_DIR"), "/w/other", "b", time.Hour, 2, nil)
			taken, err := other.TryAcquireFresh(2)
			require.NoError(t, err)
			require.True(t, taken)
			require.NoError(t, other.WriteMeta(2))
			stdout := captureStdout(t)

			require.NoError(t, executeQuietly(t, newDBSlotInfraFlagCommand()))

			assert.Equal(t, "--no-recreate\n", readCalls(t, stdout))
		})
	})
}

func Test_newDBSlotStopCommand(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("保持するスロットの app だけを停止し、リースは残す", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)

			require.NoError(t, executeQuietly(t, newDBSlotStopCommand()))

			assert.Equal(t, "gobp-wt-1 compose --profile development -f docker-compose.yaml down\n", readCalls(t, calls))
			owned, err := registry.OwnedBySelf(1)
			require.NoError(t, err)
			assert.True(t, owned)
		})
	})
}

func Test_newDBSlotRequireOwnerCommand(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の --db を、省略とみなさず断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, executeQuietly(t, newDBSlotRequireOwnerCommand(), "--db="), "the database name is empty")
		})

		t.Run("未知の役割を断る", func(t *testing.T) {
			t.Parallel()

			err := executeQuietly(t, newDBSlotRequireOwnerCommand(), "--db=x", "--role=prd")
			require.ErrorContains(t, err, "unknown database role")
		})

		t.Run("旗の付け忘れで余った引数を、無視せず断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, executeQuietly(t, newDBSlotRequireOwnerCommand(), "wt3_local"), "unknown command")
		})
	})
}

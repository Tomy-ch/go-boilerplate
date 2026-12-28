package main

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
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
	// 取得まで進んでも、共有の PostgreSQL に使い捨ての台帳を記録させない。
	t.Setenv("GOBP_DB_POOL_PGHOST", "127.0.0.1")
	t.Setenv("GOBP_DB_POOL_PGPORT", "1")
	t.Setenv("GOBP_DB_POOL_PGUSER", "dbslot_it_no_such_role")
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
			requireAccepted(t, "move-registry")
			requireAccepted(t, "require-owner")
			requireAccepted(t, "hold-slot", "--fd", "9")
			requireAccepted(t, "hold-slot", "--fd", "9", "--db", "wt3_local")
			requireAccepted(t, "hold-slot", "--fd", "9", "--db", "wt3_local", "--role", "local")
			requireAccepted(t, "hold-slot", "--fd", "9", "--db", "wt3_local", "--allow-no-git")
			requireAccepted(t, "require-owner", "--db", "wt3_local")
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
	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("生成が動いていれば、何も止めずに断る", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)
			holdSchemaGenLock(t, "gen_schema_wt1")

			require.ErrorContains(t, executeQuietly(t, newDBSlotReleaseCommand()), "a schema generation is running")

			assert.True(t, registry.Exists(1))
			assert.FileExists(t, ".gobp-db-slot")
			assert.NoFileExists(t, calls)
		})

		t.Run("ターゲットが使っていれば、何も止めずに断る", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)
			lock := openSlotUseLock(t, "wt1")
			require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_SH))

			require.ErrorContains(t, executeQuietly(t, newDBSlotReleaseCommand()), "a make target is using the databases")

			assert.True(t, registry.Exists(1))
			assert.FileExists(t, ".gobp-db-slot")
			assert.NoFileExists(t, calls)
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

// holdSchemaGenLock は、HOME の下の決まった場所で name のロックを持ち、その記述子の番号を返します。
func holdSchemaGenLock(t *testing.T, name string) string {
	t.Helper()

	lock, ok, err := dbslot.NewSchemaGenLocks(filepath.Join(os.Getenv("HOME"), ".cache", "gobp-schema-gen")).TryLock(name)
	require.NoError(t, err)
	require.True(t, ok)
	t.Cleanup(func() { _ = lock.Close() })

	return strconv.Itoa(int(lock.Fd()))
}

// openSlotUseLock は、.makefiles/database/pool.mk の hold_slot が開く場所の、name のロックのファイルを開きます。
func openSlotUseLock(t *testing.T, name string) *os.File {
	t.Helper()

	home, err := os.UserHomeDir()
	require.NoError(t, err)
	dir := filepath.Join(home, ".cache", "gobp-slot-use")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	f, err := root.Create(name + ".lock")
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	return f
}

func Test_newSlotUseLocks(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("HOME が分からなければエラーを返す", func(t *testing.T) {
			t.Setenv("HOME", "")

			_, err := newSlotUseLocks()

			require.Error(t, err)
		})
	})
}

func Test_newSlotSchemaGenLocks(t *testing.T) {
	t.Run("正常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("台帳の置き場所を分けても、HOME の下の同じ場所を使う", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			enterLeasedCheckout(t)
			holdSchemaGenLock(t, "gen_schema_wt1")

			locks, err := newSlotSchemaGenLocks()
			require.NoError(t, err)

			_, ok, err := locks.TryLock("gen_schema_wt1")
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("HOME が分からなければエラーを返す", func(t *testing.T) {
			t.Setenv("HOME", "")

			_, err := newSlotSchemaGenLocks()

			require.Error(t, err)
		})
	})
}

func Test_newDBSlotRequireSchemaGenCommand(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("環境変数の指すロックを持っていれば通す", func(t *testing.T) {
			enterLeasedCheckout(t)
			t.Setenv(dbslot.SchemaGenDBEnv, "gen_schema_wt1")
			t.Setenv(dbslot.SchemaGenLockEnv, holdSchemaGenLock(t, "gen_schema_wt1"))

			require.NoError(t, executeQuietly(t, newDBSlotRequireSchemaGenCommand()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("記述子の番号が無ければ断る", func(t *testing.T) {
			enterLeasedCheckout(t)
			t.Setenv(dbslot.SchemaGenDBEnv, "gen_schema_wt1")
			t.Setenv(dbslot.SchemaGenLockEnv, "")

			require.ErrorContains(t, executeQuietly(t, newDBSlotRequireSchemaGenCommand()), "lock is not held")
		})
	})
}

func Test_newDBSlotWithSchemaGenCommand(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行するコマンドが無ければ断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, executeQuietly(t, newDBSlotWithSchemaGenCommand()), "requires at least 1 arg")
		})
	})
}

func Test_newDBSlotAcquireCommand(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("スロットを持たない checkout の生成が動いていれば、取る前に断る", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			_, calls := enterLeasedCheckout(t)
			require.NoError(t, os.Remove(".gobp-db-slot"))
			writeStubGit(t, filepath.Dir(calls))
			holdSchemaGenLock(t, "gen_schema")

			require.ErrorContains(t, executeQuietly(t, newDBSlotAcquireCommand()), "a schema generation is running")

			assert.NoFileExists(t, calls)
		})

		t.Run("スロットを持たない checkout のターゲットが動いていれば、取る前に断る", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			_, calls := enterLeasedCheckout(t)
			require.NoError(t, os.Remove(".gobp-db-slot"))
			writeStubGit(t, filepath.Dir(calls))
			lock := openSlotUseLock(t, "default")
			require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_SH))

			require.ErrorContains(t, executeQuietly(t, newDBSlotAcquireCommand()), "a make target is using the databases")

			assert.NoFileExists(t, calls)
		})
	})
}

func Test_newDBSlotHoldSlotCommand(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("makefile の開く場所のファイルにロックを付け、そのスロットの解放を断らせる", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			_, calls := enterLeasedCheckout(t)
			writeStubGit(t, filepath.Dir(calls))
			fd := strconv.Itoa(int(openSlotUseLock(t, "wt1").Fd()))

			require.NoError(t, executeQuietly(t, newDBSlotHoldSlotCommand(), "--fd", fd, "--db", "wt1_local", "--role", "local"))

			require.ErrorContains(t, executeQuietly(t, newDBSlotReleaseCommand()), "a make target is using the databases")
		})

		t.Run("git の無いコンテナでは、HOME が分からず、記述子が閉じていても通す", func(t *testing.T) {
			enterLeasedCheckout(t)
			t.Setenv("HOME", "")

			require.NoError(t, executeQuietly(t, newDBSlotHoldSlotCommand(), "--fd", "-1", "--db", "wt9_local", "--allow-no-git"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("HOME が分からなければ、ロックを省かずに断る", func(t *testing.T) {
			_, calls := enterLeasedCheckout(t)
			writeStubGit(t, filepath.Dir(calls))
			fd := strconv.Itoa(int(openSlotUseLock(t, "wt1").Fd()))
			t.Setenv("HOME", "")

			require.ErrorContains(t, executeQuietly(t, newDBSlotHoldSlotCommand(), "--fd", fd), "failed to create the slot-use lock dir")
		})

		t.Run("所有しない DB は断り、ロックを残さず、そのスロットを解放できる", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)
			writeStubGit(t, filepath.Dir(calls))
			fd := strconv.Itoa(int(openSlotUseLock(t, "wt1").Fd()))

			err := executeQuietly(t, newDBSlotHoldSlotCommand(), "--fd", fd, "--db", "local")
			require.ErrorContains(t, err, "does not own the database")

			require.NoError(t, executeQuietly(t, newDBSlotReleaseCommand()))
			assert.False(t, registry.Exists(1))
		})

		t.Run("記述子の番号が無ければ断る", func(t *testing.T) { //nolint:paralleltest // 並びの試験が t.Setenv を使う
			require.ErrorContains(t, executeQuietly(t, newDBSlotHoldSlotCommand()), "required flag")
		})
	})
}

func Test_newDBSlotCommand_moveRegistry(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("move-registry は、台帳の記録を読みに行き、読めなければスロットに触れずに失敗する", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			registry, calls := enterLeasedCheckout(t)

			err := executeQuietly(t, newDBSlotCommand(), "move-registry")

			require.ErrorContains(t, err, "failed to connect to postgres")
			assert.Equal(t, "gobp-shared compose --profile database up -d --wait --no-recreate database\n", readCalls(t, calls))
			assert.True(t, registry.Exists(1))
		})
	})
}

func Test_defaultPoolDirs(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("XDG_CACHE_HOME が無ければ、ホームの .cache だけを返す", func(t *testing.T) {
			t.Setenv("HOME", "/home-dir")
			t.Setenv("XDG_CACHE_HOME", "")

			assert.Equal(t, []string{"/home-dir/.cache/gobp-db-pool"}, defaultPoolDirs())
		})

		t.Run("XDG_CACHE_HOME が在れば、それを先に、ホームの .cache も返す", func(t *testing.T) {
			t.Setenv("HOME", "/home-dir")
			t.Setenv("XDG_CACHE_HOME", "/xdg")

			assert.Equal(t, []string{"/xdg/gobp-db-pool", "/home-dir/.cache/gobp-db-pool"}, defaultPoolDirs())
		})
	})
}

func Test_poolDir(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("GOBP_DB_POOL_DIR が在ればそれを、無ければ既定の先頭を返す", func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", "/xdg")
			t.Setenv("GOBP_DB_POOL_DIR", "/custom")
			assert.Equal(t, "/custom", poolDir())

			t.Setenv("GOBP_DB_POOL_DIR", "")
			assert.Equal(t, "/xdg/gobp-db-pool", poolDir())
		})
	})
}

func Test_slotConfig(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("台帳を分けていても、既定の台帳の場所を渡す", func(t *testing.T) {
			t.Setenv("HOME", "/home-dir")
			t.Setenv("XDG_CACHE_HOME", "")
			t.Setenv("GOBP_DB_POOL_DIR", "/custom")

			cfg, err := slotConfig("/w/self")

			require.NoError(t, err)
			assert.Equal(t, []string{"/home-dir/.cache/gobp-db-pool"}, cfg.DefaultRegistries)
		})
	})
}

// writeStubGit は、主 checkout の構成を答える偽の git を bin に置きます。
func writeStubGit(t *testing.T, bin string) {
	t.Helper()

	git := "#!/bin/sh\nprintf '.git\\n.git\\n'\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(git), 0o700)) //nolint:gosec // 起動するスタブなので実行権限が要る
}

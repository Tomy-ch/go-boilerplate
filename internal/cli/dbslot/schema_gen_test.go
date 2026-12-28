package dbslot

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const (
	// schemaGenHelperEnv があると、テストの実行ファイルは、テストの代わりに、値の指す補助の処理を 1 度だけ動かします。
	// exec に置き換わる側と、ロックを引き継ぐ側は、テストと別のプロセスでなければ確かめられないためです。
	schemaGenHelperEnv = "DBSLOT_TEST_SCHEMA_GEN"

	helperRun     = "run"
	helperRequire = "require"

	mainCheckoutDirs   = ".git\n.git\n"
	linkedWorktreeDirs = "/repo/.git/worktrees/wt3\n/repo/.git\n"
)

func TestMain(m *testing.M) {
	mode := os.Getenv(schemaGenHelperEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	if mode == helperShareSlot || mode == helperProbeSlot {
		os.Exit(slotUseHelper(mode, os.Args[1:]))
	}

	dir, err := os.Getwd()
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	resolver := NewResolver(Config{Root: dir}, probeStub{dirs: mainCheckoutDirs}.probe(), nil, io.Discard)
	gen := NewSchemaGen(resolver, NewSchemaGenLocks(dir), nil, os.Stderr)

	if mode == helperRequire {
		err = gen.RequireLock(os.Getenv(SchemaGenDBEnv), os.Getenv(SchemaGenLockEnv))
	} else {
		err = gen.Run(context.Background(), os.Args[1:])
	}
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

// lockedCommand は、別のプロセスで command に置き換わる、ロックを取るコマンドを返します。
func lockedCommand(t *testing.T, dir string, command ...string) *exec.Cmd {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, self, command...) //nolint:gosec // 引数はテストの中の固定値だけ
	cmd.Env = append(os.Environ(), schemaGenHelperEnv+"="+helperRun)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second

	return cmd
}

// startLocked は、script を、ロックを持つ sh で始め、script が 1 行を出すまで待ちます。
// 戻り値を閉じると、script の読む標準入力が終わります。
func startLocked(t *testing.T, dir, script string) (*exec.Cmd, io.Closer) {
	t.Helper()

	cmd := lockedCommand(t, dir, "sh", "-c", script)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", line)

	return cmd, stdin
}

func holdLock(t *testing.T, locks *SchemaGenLocks, name string) *heldLock {
	t.Helper()

	f, ok, err := locks.TryLock(name)
	require.NoError(t, err)
	require.True(t, ok)
	t.Cleanup(func() { _ = f.Close() })

	return f
}

func requireLocked(t *testing.T, locks *SchemaGenLocks, name string) {
	t.Helper()

	_, ok, err := locks.TryLock(name)
	require.NoError(t, err)
	require.False(t, ok)
}

// releaseLater は、少し後に holder のロックを放します。待たずに取ろうとする実装なら、放される前に失敗します。
// 放し終わるのを後始末で待つため、holder を閉じる後始末は、これより先に登録します。
func releaseLater(t *testing.T, holder io.Closer) {
	t.Helper()

	released := make(chan struct{})
	time.AfterFunc(50*time.Millisecond, func() {
		defer close(released)
		_ = holder.Close()
	})
	t.Cleanup(func() { <-released })
}

// envValue は、env の中の key の値を返します。key がちょうど 1 つでなければ失敗させます。
func envValue(t *testing.T, env []string, key string) string {
	t.Helper()

	var values []string
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			values = append(values, value)
		}
	}
	require.Len(t, values, 1)

	return values[0]
}

// unexpectedExec は、コマンドを始めてはならないケースの exec です。
func unexpectedExec(t *testing.T) func(string, []string, []string) error {
	t.Helper()

	return func(_ string, argv, _ []string) error {
		t.Errorf("始めてはならないコマンドを始めた: %v", argv)

		return nil
	}
}

func TestNewSchemaGenLocks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した場所をそのまま使う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, &SchemaGenLocks{dir: "/locks"}, NewSchemaGenLocks("/locks"))
		})
	})
}

func TestNewSchemaGen(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した依存を保持し、渡した exec を使う", func(t *testing.T) {
			t.Parallel()

			resolver, logw := newResolver(t, t.TempDir(), probeStub{})
			locks := NewSchemaGenLocks(t.TempDir())

			gen := NewSchemaGen(resolver, locks, func(string, []string, []string) error { return errBoom }, logw)

			assert.Same(t, resolver, gen.resolver)
			assert.Same(t, locks, gen.locks)
			assert.Same(t, logw, gen.logw)
			require.ErrorIs(t, gen.exec("", nil, nil), errBoom)
		})
	})
}

func Test_heldLock_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記述子の複製が開いたままでも、ロックを外す", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			held := holdLock(t, locks, "gen_schema")
			dup, err := dupCloseOnExec(int(held.Fd()))
			require.NoError(t, err)
			defer func() { _ = syscall.Close(dup) }()

			require.NoError(t, held.Close())

			holdLock(t, locks, "gen_schema")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた後にもう一度閉じると、解錠と閉じる処理の両方のエラーを返す", func(t *testing.T) {
			t.Parallel()

			held := holdLock(t, NewSchemaGenLocks(t.TempDir()), "gen_schema")
			require.NoError(t, held.Close())

			err := held.Close()

			require.ErrorIs(t, err, syscall.EBADF)
			require.ErrorIs(t, err, os.ErrClosed)
		})
	})
}

func TestSchemaGenLocks_Lock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("誰も持っていなければ、待つ知らせを出さずに取る", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())

			f, err := locks.Lock("gen_schema", func() { t.Error("待っていないのに知らせた") })
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			requireLocked(t, locks, "gen_schema")
		})

		t.Run("ほかが持っていれば、1 度だけ知らせ、放されてから取る", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			holder := holdLock(t, locks, "gen_schema")
			waited := 0

			f, err := locks.Lock("gen_schema", func() {
				waited++
				requireLocked(t, locks, "gen_schema")
				releaseLater(t, holder)
			})
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			assert.Equal(t, 1, waited)
			require.NoError(t, locks.Verify("gen_schema", int(f.Fd())))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成用でない名前は断る", func(t *testing.T) {
			t.Parallel()

			_, err := NewSchemaGenLocks(t.TempDir()).Lock("local", func() {})

			require.ErrorIs(t, err, errNotSchemaGenDB)
		})
	})
}

func TestSchemaGenLocks_TryLock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかが持っていれば、待たずに取れなかったことを返す", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")

			f, ok, err := locks.TryLock("gen_schema")

			require.NoError(t, err)
			assert.False(t, ok)
			assert.Nil(t, f)
		})

		t.Run("別のデータベースのロックとは重ならない", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema_wt1")

			f, ok, err := locks.TryLock("gen_schema_wt2")

			require.NoError(t, err)
			require.True(t, ok)
			require.NoError(t, f.Close())
		})

		t.Run("戻り値を閉じると、次が取れる", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			require.NoError(t, holdLock(t, locks, "gen_schema").Close())

			holdLock(t, locks, "gen_schema")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックのファイルを開けなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "gen_schema.lock"), dirPerm))

			_, ok, err := NewSchemaGenLocks(dir).TryLock("gen_schema")

			require.ErrorContains(t, err, "failed to open the schema-generation lock")
			assert.False(t, ok)
		})
	})
}

func TestSchemaGenLocks_Verify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを持つ記述子を認め、確かめた後もロックを残す", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			f := holdLock(t, locks, "gen_schema")

			require.NoError(t, locks.Verify("gen_schema", int(f.Fd())))

			requireLocked(t, locks, "gen_schema")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のデータベースのロックを持つ記述子は断る", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			f := holdLock(t, locks, "gen_schema_wt1")

			require.ErrorIs(t, locks.Verify("gen_schema_wt2", int(f.Fd())), errSchemaGenLockMissing)
		})

		t.Run("同じファイルでも、ほかがロックを持っていれば断る", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")
			other, err := locks.open("gen_schema")
			require.NoError(t, err)
			defer func() { _ = other.Close() }()

			require.ErrorIs(t, locks.Verify("gen_schema", int(other.Fd())), errSchemaGenLockMissing)
		})

		t.Run("同じファイルを開いただけで、誰もロックを持っていなければ断る", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			f, err := locks.open("gen_schema")
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			require.ErrorIs(t, locks.Verify("gen_schema", int(f.Fd())), errSchemaGenLockMissing)
		})

		t.Run("開いていない番号は、ロックのファイルを開く前に断る", func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "locks")

			require.ErrorIs(t, NewSchemaGenLocks(dir).Verify("gen_schema", -1), errSchemaGenLockMissing)

			assert.NoDirExists(t, dir)
		})

		t.Run("生成用でない名前は断る", func(t *testing.T) {
			t.Parallel()

			f := holdLock(t, NewSchemaGenLocks(t.TempDir()), "gen_schema")

			require.ErrorIs(t, NewSchemaGenLocks(t.TempDir()).Verify("", int(f.Fd())), errNotSchemaGenDB)
		})
	})
}

func TestSchemaGenLocks_open(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い置き場所を、利用者だけが使える権限で作る", func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "cache", "locks")

			f, err := NewSchemaGenLocks(dir).open("gen_schema_wt12")
			require.NoError(t, err)
			require.NoError(t, f.Close())

			info, err := os.Stat(dir)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(dirPerm), info.Mode().Perm())
			assert.FileExists(t, filepath.Join(dir, "gen_schema_wt12.lock"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場所の外を指す名前は断る", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			_, err := NewSchemaGenLocks(filepath.Join(dir, "locks")).open("../gen_schema")

			require.ErrorIs(t, err, errNotSchemaGenDB)
			assert.NoFileExists(t, filepath.Join(dir, "gen_schema.lock"))
		})

		t.Run("生成用の名前の後ろに続きがあれば断る", func(t *testing.T) {
			t.Parallel()

			_, err := NewSchemaGenLocks(t.TempDir()).open("gen_schema_wt1_local")

			require.ErrorIs(t, err, errNotSchemaGenDB)
		})

		t.Run("置き場所を作れなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "file")
			require.NoError(t, os.WriteFile(file, nil, filePerm))

			_, err := NewSchemaGenLocks(filepath.Join(file, "locks")).open("gen_schema")

			require.ErrorContains(t, err, "failed to create the schema-generation lock dir")
		})
	})
}

func TestSchemaGen_Run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有する生成用データベースのロックを持ったまま、その名前を渡してコマンドを始める", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			resolver, _ := newResolver(t, root, probeStub{dirs: linkedWorktreeDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			started := false
			gen := NewSchemaGen(resolver, locks, func(path string, argv, env []string) error {
				started = true
				assert.True(t, filepath.IsAbs(path), path)
				assert.Equal(t, []string{"sh", "-c", "exit 0"}, argv)
				assert.Equal(t, "gen_schema_wt3", envValue(t, env, SchemaGenDBEnv))
				fd, err := strconv.Atoi(envValue(t, env, SchemaGenLockEnv))
				assert.NoError(t, err)
				assert.NoError(t, locks.Verify("gen_schema_wt3", fd))

				return nil
			}, io.Discard)

			require.NoError(t, gen.Run(t.Context(), []string{"sh", "-c", "exit 0"}))

			assert.True(t, started)
		})

		t.Run("ほかの生成が動いていれば、終わるまで始めない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			holder := holdLock(t, locks, "gen_schema")
			var order []string
			logw := writerFunc(func(p []byte) (int, error) {
				assert.Contains(t, string(p), "waiting for another schema generation to finish (gen_schema)")
				order = append(order, "waiting")
				releaseLater(t, holder)

				return len(p), nil
			})
			gen := NewSchemaGen(resolver, locks, func(_ string, _, env []string) error {
				order = append(order, "started")
				fd, err := strconv.Atoi(envValue(t, env, SchemaGenLockEnv))
				assert.NoError(t, err)
				assert.NoError(t, locks.Verify("gen_schema", fd))

				return nil
			}, logw)

			require.NoError(t, gen.Run(t.Context(), []string{"sh"}))

			assert.Equal(t, []string{"waiting", "started"}, order)
		})

		t.Run("コマンドが動く間だけロックを持ち、終了コードをそのまま返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			locks := NewSchemaGenLocks(dir)
			cmd, stdin := startLocked(t, dir, "echo ready; read -r line; exit 7")
			requireLocked(t, locks, "gen_schema")

			require.NoError(t, stdin.Close())
			err := cmd.Wait()

			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			assert.Equal(t, 7, exit.ExitCode())
			holdLock(t, locks, "gen_schema")
		})

		t.Run("コマンドだけが強制終了しても、残った子が終わるまでロックを放さない", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			locks := NewSchemaGenLocks(dir)
			cmd, stdin := startLocked(t, dir, "sh -c 'echo ready; read -r line'; exit 0")
			require.NoError(t, cmd.Process.Signal(syscall.SIGKILL))
			state, err := cmd.Process.Wait()
			require.NoError(t, err)
			require.False(t, state.Exited())
			requireLocked(t, locks, "gen_schema")

			require.NoError(t, stdin.Close())

			f, err := locks.Lock("gen_schema", func() {})
			require.NoError(t, err)
			require.NoError(t, f.Close())
		})

		t.Run("始めたコマンドの孫からも、本物のロックだと確かめられる", func(t *testing.T) {
			t.Parallel()

			self, err := os.Executable()
			require.NoError(t, err)

			cmd := lockedCommand(t, t.TempDir(), "sh", "-c", schemaGenHelperEnv+"="+helperRequire+` "$0"; exit $?`, self)
			output, err := cmd.CombinedOutput()

			require.NoError(t, err, string(output))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを持つコマンドの中からもう一度呼べば、待たずに断る", func(t *testing.T) {
			t.Parallel()

			self, err := os.Executable()
			require.NoError(t, err)

			output, err := lockedCommand(t, t.TempDir(), self, "sh", "-c", "echo started").CombinedOutput()

			require.Error(t, err)
			assert.Contains(t, string(output), errSchemaGenNested.Error())
			assert.NotContains(t, string(output), "started")
		})

		t.Run("別のデータベースのロックを持つコマンドの中から、名前を消して呼んでも、待たずに断る", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			cmd := lockedCommand(t, dir, "sh", "-c", "echo started")
			cmd.ExtraFiles = []*os.File{holdLock(t, NewSchemaGenLocks(dir), "gen_schema_wt3").File} // 子では 3 番になる
			cmd.Env = append(cmd.Env, SchemaGenDBEnv+"=", SchemaGenLockEnv+"=3")

			output, err := cmd.CombinedOutput()

			require.Error(t, err)
			assert.Contains(t, string(output), errSchemaGenNested.Error())
			assert.NotContains(t, string(output), "started")
		})

		t.Run("見つからないコマンドのためにロックを取らない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})
			dir := filepath.Join(t.TempDir(), "locks")
			gen := NewSchemaGen(resolver, NewSchemaGenLocks(dir), unexpectedExec(t), io.Discard)

			require.ErrorIs(t, gen.Run(t.Context(), []string{"no-such-command-for-dbslot"}), exec.ErrNotFound)

			assert.NoDirExists(t, dir)
		})

		t.Run("所有するデータベースが無ければ始めない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: linkedWorktreeDirs})
			gen := NewSchemaGen(resolver, NewSchemaGenLocks(t.TempDir()), unexpectedExec(t), io.Discard)

			require.ErrorIs(t, gen.Run(t.Context(), []string{"sh"}), errNoDatabaseOwner)
		})

		t.Run("ロックを待つ間にスロットを失えば始めない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			owned := true
			resolver, _ := newResolverWithLease(t, root, probeStub{dirs: linkedWorktreeDirs},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return owned, nil }})
			locks := NewSchemaGenLocks(t.TempDir())
			holder := holdLock(t, locks, "gen_schema_wt3")
			gen := NewSchemaGen(resolver, locks, unexpectedExec(t), writerFunc(func(p []byte) (int, error) {
				owned = false

				return len(p), holder.Close()
			}))

			require.ErrorIs(t, gen.Run(t.Context(), []string{"sh"}), errNoDatabaseOwner)
		})

		t.Run("ロックを待つ間に生成用データベースが替われば始めない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			resolver, _ := newResolver(t, root, probeStub{dirs: mainCheckoutDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			holder := holdLock(t, locks, "gen_schema_wt3")
			gen := NewSchemaGen(resolver, locks, unexpectedExec(t), writerFunc(func(p []byte) (int, error) {
				if err := os.Remove(filepath.Join(root, slotFileName)); err != nil {
					return 0, err
				}

				return len(p), holder.Close()
			}))

			err := gen.Run(t.Context(), []string{"sh"})

			require.ErrorIs(t, err, errSchemaGenDBChanged)
			require.ErrorContains(t, err, "gen_schema_wt3 -> gen_schema")
		})

		t.Run("コマンドを始められなければ、その理由を返す", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})
			gen := NewSchemaGen(resolver, NewSchemaGenLocks(t.TempDir()),
				func(string, []string, []string) error { return errBoom }, io.Discard)

			require.ErrorIs(t, gen.Run(t.Context(), []string{"sh"}), errBoom)
		})
	})
}

func TestSchemaGen_SwitchSlot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout では、切り替えが終わるまで既定の生成を始めさせない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			switched := false

			require.NoError(t, NewSchemaGen(resolver, locks, nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error {
				switched = true
				requireLocked(t, locks, "gen_schema")

				return nil
			}))

			assert.True(t, switched)
			holdLock(t, locks, "gen_schema")
		})

		t.Run("git の無い環境では、既定の生成のロックを取らずに切り替える", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})
			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")

			err := NewSchemaGen(resolver, locks, nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error { return errBoom })

			require.ErrorIs(t, err, errBoom)
		})

		t.Run("リンク worktree は、主 checkout の生成を待たずに切り替える", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: linkedWorktreeDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")

			err := NewSchemaGen(resolver, locks, nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error { return errBoom })

			require.ErrorIs(t, err, errBoom)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定の生成が動いていれば、切り替えない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")

			err := NewSchemaGen(resolver, locks, nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("生成の途中で切り替えた")

				return nil
			})

			require.ErrorIs(t, err, errSchemaGenRunning)
		})

		t.Run("スロットを持つ主 checkout でも、既定の生成が動いていれば切り替えない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			resolver, _ := newResolver(t, root, probeStub{dirs: mainCheckoutDirs})
			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")

			err := NewSchemaGen(resolver, locks, nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("生成の途中で切り替えた")

				return nil
			})

			require.ErrorIs(t, err, errSchemaGenRunning)
		})

		t.Run("git の構成を読み取れなければ、切り替えない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			err := NewSchemaGen(resolver, nil, nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("確かめられないまま切り替えた")

				return nil
			})

			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})

		t.Run("ロックを確かめられなければ、切り替えない", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "gen_schema.lock"), dirPerm))

			err := NewSchemaGen(resolver, NewSchemaGenLocks(dir), nil, io.Discard).SwitchSlot(t.Context(), func(context.Context) error {
				t.Error("確かめられないまま切り替えた")

				return nil
			})

			require.ErrorContains(t, err, "failed to open the schema-generation lock")
		})
	})
}

func Test_dupCloseOnExec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じファイルを指し、起動するコマンドには引き継がれない", func(t *testing.T) {
			t.Parallel()

			f, err := os.Create(filepath.Join(t.TempDir(), "lock"))
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			fd, err := dupCloseOnExec(int(f.Fd()))
			require.NoError(t, err)
			dup := os.NewFile(uintptr(fd), "dup")
			defer func() { _ = dup.Close() }()

			want, err := f.Stat()
			require.NoError(t, err)
			got, err := dup.Stat()
			require.NoError(t, err)
			assert.True(t, os.SameFile(want, got))

			//nolint:gosec // 引数は記述子の番号だけ
			err = exec.CommandContext(t.Context(), "test", "-e", "/dev/fd/"+strconv.Itoa(fd)).Run()

			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, 1, exitErr.ExitCode())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いていない番号ならエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := dupCloseOnExec(-1)

			require.ErrorIs(t, err, syscall.EBADF)
		})
	})
}

func Test_openLockFile(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が置き場所の外を指せば、開かずに、ロックの呼び名を添えてエラーを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			_, err := openLockFile(filepath.Join(dir, "locks"), "../outside", "some lock")

			require.ErrorContains(t, err, "failed to open the some lock")
			assert.NoFileExists(t, filepath.Join(dir, "outside.lock"))
		})
	})
}

func Test_lockOrClose(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかが持っていれば、開いたファイルを閉じて、取れなかったことを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			holdLock(t, NewSchemaGenLocks(dir), "gen_schema")
			f, err := openLockFile(dir, "gen_schema", schemaGenLock)
			require.NoError(t, err)

			_, ok, err := lockOrClose(f, schemaGenLock)

			require.NoError(t, err)
			assert.False(t, ok)
			require.ErrorIs(t, f.Close(), os.ErrClosed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを試せなければ、ほかが持っているとはみなさずエラーを返す", func(t *testing.T) {
			t.Parallel()

			f, err := openLockFile(t.TempDir(), "gen_schema", schemaGenLock)
			require.NoError(t, err)
			require.NoError(t, f.Close())

			_, ok, err := lockOrClose(f, "some lock")

			require.ErrorContains(t, err, "failed to acquire the some lock")
			assert.False(t, ok)
		})
	})
}

func Test_tryFlock(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかが持っていれば EWOULDBLOCK を返す", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")
			f, err := locks.open("gen_schema")
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			require.ErrorIs(t, tryFlock(f), syscall.EWOULDBLOCK)
		})
	})
}

func TestSchemaGen_RequireLock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを持つ記述子の番号を認める", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{})
			locks := NewSchemaGenLocks(t.TempDir())
			f := holdLock(t, locks, "gen_schema")

			require.NoError(t, NewSchemaGen(resolver, locks, nil, io.Discard).
				RequireLock("gen_schema", strconv.Itoa(int(f.Fd()))))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号が渡されていなければ断り、公開のターゲットを案内する", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{})
			gen := NewSchemaGen(resolver, NewSchemaGenLocks(t.TempDir()), nil, io.Discard)

			err := gen.RequireLock("gen_schema", "")

			require.ErrorIs(t, err, errSchemaGenLockMissing)
			require.ErrorContains(t, err, "run the public make target instead")
		})
	})
}

func TestSchemaGen_ownedDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットを持たない主 checkout は、既定の名前を使う", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{dirs: mainCheckoutDirs})

			name, err := NewSchemaGen(resolver, nil, nil, io.Discard).ownedDB(t.Context())

			require.NoError(t, err)
			assert.Equal(t, "gen_schema", name)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git の無い環境では、主 checkout の名前を使わず断る", func(t *testing.T) {
			t.Parallel()

			resolver, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})

			_, err := NewSchemaGen(resolver, nil, nil, io.Discard).ownedDB(t.Context())

			require.ErrorIs(t, err, errNoSchemaGenDB)
		})

		t.Run("git の無い環境でリースを確かめられなければ、その理由を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			resolver, _ := newResolverWithLease(t, root, probeStub{lookErr: errGitFailed},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			_, err := NewSchemaGen(resolver, nil, nil, io.Discard).ownedDB(t.Context())

			require.ErrorIs(t, err, errBoom)
		})

		t.Run("リースを確かめられなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			resolver, _ := newResolverWithLease(t, root, probeStub{dirs: mainCheckoutDirs},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			_, err := NewSchemaGen(resolver, nil, nil, io.Discard).ownedDB(t.Context())

			require.ErrorIs(t, err, errBoom)
		})
	})
}

func Test_inheritableFD(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("make -j の使う小さい番号を避け、exec の後も開いたままの記述子を返す", func(t *testing.T) {
			t.Parallel()

			f := holdLock(t, NewSchemaGenLocks(t.TempDir()), "gen_schema")

			fd, err := inheritableFD(int(f.Fd()))
			require.NoError(t, err)
			defer func() { _ = syscall.Close(fd) }()

			assert.GreaterOrEqual(t, fd, minInheritedFD)
			// 閉じる印は記述子ごとに付く。複製は、元の印を引き継がない。
			cmd := exec.CommandContext(t.Context(), "sh", "-c", `[ -e "/dev/fd/$0" ]`, strconv.Itoa(fd)) //nolint:gosec // 引数は数字だけ
			require.NoError(t, cmd.Run())
		})

		t.Run("途中で作った小さい番号の記述子を残さない", func(t *testing.T) {
			t.Parallel()

			f := holdLock(t, NewSchemaGenLocks(t.TempDir()), "gen_schema")
			want, err := f.Stat()
			require.NoError(t, err)

			fd, err := inheritableFD(int(f.Fd()))
			require.NoError(t, err)
			defer func() { _ = syscall.Close(fd) }()

			var left []int
			for n := range minInheritedFD {
				if info, err := os.Stat("/dev/fd/" + strconv.Itoa(n)); err == nil && n != int(f.Fd()) && os.SameFile(want, info) {
					left = append(left, n)
				}
			}
			assert.Empty(t, left)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いていない記述子はエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := inheritableFD(-1)

			require.True(t, xerrors.Is(err, syscall.EBADF), err)
		})
	})
}

func Test_replaceEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前からある同じ名前をすべて除き、似た名前と元の環境は変えない", func(t *testing.T) {
			t.Parallel()

			environ := strings.Fields("DB=old DB_NAME=x DB=older PATH=/bin")

			got := replaceEnv(environ, "DB", "new")

			assert.Equal(t, []string{"DB_NAME=x", "PATH=/bin", "DB=new"}, got)
			assert.Equal(t, strings.Fields("DB=old DB_NAME=x DB=older PATH=/bin"), environ)
		})
	})
}

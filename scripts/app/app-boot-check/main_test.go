package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// healthyServer は、空いているポートで待ち受け、その番号を TEST_PORT_FILE に書いて /ready に 200 を返すサーバ。
	healthyServer = `package main

import (
	"net"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "serve" || os.Getenv("PORT") != os.Getenv("TEST_WANT_PORT") {
		os.Exit(3)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(4)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	if os.WriteFile(os.Getenv("TEST_PORT_FILE"), []byte(port), 0o600) != nil {
		os.Exit(5)
	}
	http.HandleFunc("/ready", func(http.ResponseWriter, *http.Request) {})
	_ = http.Serve(listener, nil)
}
`
	// brokenServer は、理由を書いてすぐに終わるサーバ。
	brokenServer = `package main

import "os"

func main() {
	_, _ = os.Stderr.WriteString("failed to ping DB\n")
	os.Exit(1)
}
`
)

// failingWriter は、何も書けない出力先。
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// checkout は、cmd/ に source だけを持つモジュールを作り、そのパスを返します。
func checkout(t *testing.T, source string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bootcheck\n\ngo 1.25\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "cmd"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cmd", "main.go"), []byte(source), 0o600))

	return dir
}

// portOf は、addr のポートを返します。
func portOf(t *testing.T, addr net.Addr) string {
	t.Helper()

	_, port, err := net.SplitHostPort(addr.String())
	require.NoError(t, err)

	return port
}

// respond は、handler で応えるサーバを立て、そのポートを返します。
func respond(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return portOf(t, srv.Listener.Addr())
}

// openLog は、サーバの出力を受けるファイルを作ります。
func openLog(t *testing.T) *os.File {
	t.Helper()

	log, err := os.Create(filepath.Join(t.TempDir(), "server.log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })

	return log
}

// readLog は、log にいま書かれている内容を返します。
func readLog(t *testing.T, log *os.File) string {
	t.Helper()

	content, err := os.ReadFile(log.Name())
	require.NoError(t, err)

	return string(content)
}

func Test_bootCheck_run(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("ビルドしたサーバが応答すれば、0 を返してサーバを止める", func(t *testing.T) {
			portFile := filepath.Join(t.TempDir(), "port")
			// 空きポートを先に選ぶと、サーバが使うまでに別のプロセスに取られる。確認にはテストが応え、実際のポートへ取り次ぐ。
			port := respond(t, func(w http.ResponseWriter, r *http.Request) {
				actual, err := os.ReadFile(portFile) //nolint:gosec // テストが作った一時ファイル
				if err != nil || !probeReady(r.Context(), string(actual)) {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			t.Setenv("PORT", port)
			t.Setenv("TEST_WANT_PORT", port)
			t.Setenv("TEST_PORT_FILE", portFile)
			t.Setenv("TMPDIR", t.TempDir())

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: checkout(t, healthyServer), port: port, stdout: &stdout, stderr: &stderr}.run(t.Context())

			assert.Equal(t, 0, code, stderr.String())
			assert.Contains(t, stdout.String(), "Readiness check OK (HTTP 200)")

			actual, err := os.ReadFile(portFile) //nolint:gosec // テストが作った一時ファイル
			require.NoError(t, err)
			assert.False(t, probeReady(t.Context(), string(actual)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("起動できなければ、サーバの出力と失敗を出して 1 を返す", func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: checkout(t, brokenServer), stdout: &stdout, stderr: &stderr}.run(t.Context())

			assert.Equal(t, 1, code)
			assert.Contains(t, stdout.String(), "failed to ping DB\n")
			assert.Equal(t, "Readiness check failed\n", stderr.String())
		})

		t.Run("ビルドできなければ、起動を待たずに 1 を返す", func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: checkout(t, "package main\n"), stdout: &stdout, stderr: &stderr}.run(t.Context())

			assert.Equal(t, 1, code)
			assert.NotContains(t, stdout.String(), "Waiting for server")
			assert.Contains(t, stderr.String(), "go build ./cmd/")
		})

		t.Run("一時フォルダを作れなければ、1 を返す", func(t *testing.T) {
			t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: t.TempDir(), stdout: &stdout, stderr: &stderr}.run(t.Context())

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr.String(), "missing")
		})
	})
}

func Test_bootCheck_build(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("root の cmd/ を、指定した場所へビルドする", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			binary := filepath.Join(t.TempDir(), "server")
			check := bootCheck{root: checkout(t, brokenServer), stdout: &stdout, stderr: &stderr}

			require.NoError(t, check.build(t.Context(), binary), stderr.String())
			assert.FileExists(t, binary)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コンパイルできなければ、go の出力を見せてエラーを返す", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			binary := filepath.Join(t.TempDir(), "server")
			check := bootCheck{root: checkout(t, "package main\n\nfunc main() { undefinedName() }\n"), stdout: &stdout, stderr: &stderr}

			require.ErrorContains(t, check.build(t.Context(), binary), "go build ./cmd/")
			assert.Contains(t, stderr.String(), "undefinedName")
			assert.NoFileExists(t, binary)
		})
	})
}

func Test_bootCheck_boot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答できる状態になれば、サーバの出力を見せずに止めて返る", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			started := filepath.Join(t.TempDir(), "started")
			port := respond(t, func(w http.ResponseWriter, _ *http.Request) {
				if _, err := os.Stat(started); err != nil {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			logPath := filepath.Join(t.TempDir(), "server.log")
			check := bootCheck{root: t.TempDir(), port: port, stdout: &stdout}

			require.NoError(t, check.boot(t.Context(), logPath, "sh", "-c", `echo started; : > "$0"; exec sleep 60`, started))
			assert.True(t, strings.HasSuffix(stdout.String(), "Readiness check OK (HTTP 200)\n"), stdout.String())
			assert.NotContains(t, stdout.String(), "started")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サーバが先に終わったら、標準出力と標準エラー出力の両方を見せて失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			logPath := filepath.Join(t.TempDir(), "server.log")
			check := bootCheck{root: t.TempDir(), stdout: &stdout}

			err := check.boot(t.Context(), logPath, "sh", "-c", "echo to-stdout; echo to-stderr >&2; exit 1")

			require.ErrorIs(t, err, errNotReady)
			assert.True(t, strings.HasSuffix(stdout.String(), "to-stdout\nto-stderr\n"), stdout.String())
		})

		t.Run("起動できないコマンドなら、応答を待たずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			logPath := filepath.Join(t.TempDir(), "server.log")
			check := bootCheck{root: t.TempDir(), stdout: &stdout}

			require.ErrorIs(t, check.boot(t.Context(), logPath, filepath.Join(t.TempDir(), "missing")), os.ErrNotExist)
			assert.Empty(t, stdout.String())
		})

		t.Run("起動する前から別のプロセスが応えていれば、起動せずに失敗する", func(t *testing.T) {
			t.Parallel()

			started := filepath.Join(t.TempDir(), "started")
			port := respond(t, func(http.ResponseWriter, *http.Request) {})
			check := bootCheck{root: t.TempDir(), port: port, stdout: io.Discard}

			require.ErrorIs(t, check.boot(t.Context(), filepath.Join(t.TempDir(), "server.log"), "touch", started), errPortInUse)
			assert.NoFileExists(t, started)
		})

		t.Run("サーバを root で起動する", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			check := bootCheck{root: root, stdout: &stdout}

			require.ErrorIs(t, check.boot(t.Context(), filepath.Join(t.TempDir(), "server.log"), "sh", "-c", "pwd -P; exit 1"), errNotReady)
			assert.True(t, strings.HasSuffix(stdout.String(), root+"\n"), stdout.String())
		})

		t.Run("サーバの出力を読めなければ、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			logPath := filepath.Join(t.TempDir(), "server.log")
			err := bootCheck{root: t.TempDir(), stdout: &stdout}.boot(t.Context(), logPath, "rm", logPath)

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "read server log")
		})

		t.Run("サーバの出力を見せられなければ、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			logPath := filepath.Join(t.TempDir(), "server.log")
			err := bootCheck{root: t.TempDir(), stdout: failingWriter{}}.boot(t.Context(), logPath, "sh", "-c", "echo x; exit 1")

			require.ErrorIs(t, err, io.ErrClosedPipe)
		})

		t.Run("出力の置き場を作れなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()

			logPath := filepath.Join(t.TempDir(), "missing", "server.log")

			require.ErrorIs(t, bootCheck{root: t.TempDir()}.boot(t.Context(), logPath, "true"), os.ErrNotExist)
		})
	})
}

func Test_startServer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ctx が終わると終了を求め、後始末の出力まで待つ", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			log := openLog(t)
			srv, err := startServer(ctx, t.TempDir(), log, "sh", "-c",
				`trap 'echo stopped; exit 0' TERM; echo started; while :; do sleep 0.05; done`)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return readLog(t, log) == "started\n" }, 10*time.Second, 10*time.Millisecond)

			cancel()
			<-srv.exited

			assert.Equal(t, "started\nstopped\n", readLog(t, log))
		})

		t.Run("終了の求めに応じなければ、猶予の後に強制終了する", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			log := openLog(t)
			srv, err := startServer(ctx, t.TempDir(), log, "sh", "-c", `trap '' TERM; echo started; while :; do sleep 0.05; done`)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return readLog(t, log) == "started\n" }, 10*time.Second, 10*time.Millisecond)

			canceledAt := time.Now()

			cancel()
			<-srv.exited

			assert.GreaterOrEqual(t, time.Since(canceledAt), stopGrace)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行ファイルが無ければエラーを返す", func(t *testing.T) {
			t.Parallel()

			srv, err := startServer(t.Context(), t.TempDir(), openLog(t), filepath.Join(t.TempDir(), "missing"))

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.Nil(t, srv)
		})
	})
}

func Test_server_alive(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わるまでは true、終わった後は false を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			srv, err := startServer(ctx, t.TempDir(), openLog(t), "sleep", "60")
			require.NoError(t, err)
			assert.True(t, srv.alive())

			cancel()
			<-srv.exited

			assert.False(t, srv.alive())
		})

		t.Run("exited が閉じる前でも、終わっていれば false を返す", func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), "true")
			require.NoError(t, cmd.Run())

			srv := &server{process: cmd.Process, exited: make(chan struct{})}

			assert.False(t, srv.alive())
		})
	})
}

func Test_waitReady(t *testing.T) {
	t.Parallel()

	alive := func() bool { return true }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答するまで 2 秒おきに確かめ、応答したらすぐに返る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer

				calls := 0
				probe := func(context.Context) bool {
					calls++

					return calls == 3
				}
				start := time.Now()

				assert.True(t, waitReady(t.Context(), alive, probe, &out))
				assert.Equal(t, 4*time.Second, time.Since(start))
				assert.Equal(t, "Waiting for server (1/30)\nWaiting for server (2/30)\nReadiness check OK (HTTP 200)\n", out.String())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答が無いまま 30 回確かめたら、合わせて 60 秒待って諦める", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer

				calls := 0
				probe := func(context.Context) bool {
					calls++

					return false
				}
				start := time.Now()

				assert.False(t, waitReady(t.Context(), alive, probe, &out))
				assert.Equal(t, 30, calls)
				assert.Equal(t, time.Minute, time.Since(start))
				assert.True(t, strings.HasSuffix(out.String(), "Waiting for server (30/30)\n"), out.String())
			})
		})

		t.Run("サーバが終わっていたら、確かめずに諦める", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			calls := 0
			probe := func(context.Context) bool {
				calls++

				return true
			}

			assert.False(t, waitReady(t.Context(), func() bool { return false }, probe, &out))
			assert.Zero(t, calls)
			assert.Empty(t, out.String())
		})

		t.Run("200 が返っても、サーバが終わっていれば成功にしない", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer

				exited := false
				probe := func(context.Context) bool {
					exited = true

					return true
				}

				assert.False(t, waitReady(t.Context(), func() bool { return !exited }, probe, &out))
				assert.Equal(t, "Waiting for server (1/30)\n", out.String())
			})
		})

		t.Run("待っている間に中断されたら、残りを待たずに諦める", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer

				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()

				calls := 0
				probe := func(context.Context) bool {
					calls++

					return false
				}
				start := time.Now()

				assert.False(t, waitReady(ctx, alive, probe, &out))
				assert.Equal(t, 1, calls)
				assert.Equal(t, time.Second, time.Since(start))
			})
		})
	})
}

func Test_probeReady(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("/ready が 200 を返せば true を返す", func(t *testing.T) {
			t.Parallel()

			port := respond(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/ready" {
					w.WriteHeader(http.StatusNotFound)
				}
			})

			assert.True(t, probeReady(t.Context(), port))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("200 以外の成功の応答では false を返す", func(t *testing.T) {
			t.Parallel()

			port := respond(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

			assert.False(t, probeReady(t.Context(), port))
		})

		t.Run("リダイレクトの先が 200 でも false を返す", func(t *testing.T) {
			t.Parallel()

			port := respond(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/ready" {
					http.Redirect(w, r, "/elsewhere", http.StatusFound)
				}
			})

			assert.False(t, probeReady(t.Context(), port))
		})

		t.Run("本文が途中で切れたら false を返す", func(t *testing.T) {
			t.Parallel()

			port := respond(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "10")
				_, _ = w.Write([]byte("short"))
			})

			assert.False(t, probeReady(t.Context(), port))
		})

		t.Run("2 秒以内に応えなければ false を返す", func(t *testing.T) {
			t.Parallel()

			port := respond(t, func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
			})
			start := time.Now()

			assert.False(t, probeReady(t.Context(), port))
			assert.GreaterOrEqual(t, time.Since(start), probeTimeout)
		})

		t.Run("誰も待ち受けていなければ false を返す", func(t *testing.T) {
			t.Parallel()

			// 1 番は特権ポートで、使うサービスも無い。空きポートを選ぶと、別のテストに取られることがある。
			assert.False(t, probeReady(t.Context(), "1"))
		})

		t.Run("ポートが空なら false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, probeReady(t.Context(), ""))
		})

		t.Run("ポートが URL にならない値なら false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, probeReady(t.Context(), "not a port"))
		})
	})
}

func Test_newProbeClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 秒で諦めるクライアントを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 2*time.Second, newProbeClient().Timeout)
		})
	})
}

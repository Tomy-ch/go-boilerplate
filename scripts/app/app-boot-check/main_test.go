package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// healthyServer は、PORT で待ち受けて /ready に 200 を返すサーバ。
	healthyServer = `package main

import (
	"net/http"
	"os"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		os.Exit(3)
	}
	http.HandleFunc("/ready", func(http.ResponseWriter, *http.Request) {})
	_ = http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), nil)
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

// checkout は、cmd/ に source だけを持つモジュールを作り、そのパスを返します。
func checkout(t *testing.T, source string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bootcheck\n\ngo 1.25\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "cmd"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cmd", "main.go"), []byte(source), 0o600))

	return dir
}

// freePort は、いま誰も待ち受けていないポートを返します。
func freePort(t *testing.T) string {
	t.Helper()

	var config net.ListenConfig

	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	defer listener.Close()

	return portOf(t, listener.Addr())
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

//nolint:paralleltest // PORT と TMPDIR をプロセスの環境で渡すため並列にできない
func Test_bootCheck_run(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("ビルドしたサーバが応答すれば、0 を返してサーバを止める", func(t *testing.T) {
			port := freePort(t)
			t.Setenv("PORT", port)
			t.Setenv("TMPDIR", t.TempDir())

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: checkout(t, healthyServer), port: port, stdout: &stdout, stderr: &stderr}.run(t.Context())

			assert.Equal(t, 0, code, stderr.String())
			assert.Contains(t, stdout.String(), "Readiness check OK (HTTP 200)")
			assert.False(t, probeReady(t.Context(), port))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("起動できなければ、サーバの出力と失敗を出して 1 を返す", func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: checkout(t, brokenServer), port: freePort(t), stdout: &stdout, stderr: &stderr}.run(t.Context())

			assert.Equal(t, 1, code)
			assert.Contains(t, stdout.String(), "failed to ping DB\n")
			assert.Equal(t, "Readiness check failed\n", stderr.String())
		})

		t.Run("ビルドできなければ、起動を待たずに 1 を返す", func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())

			var stdout, stderr bytes.Buffer

			code := bootCheck{root: checkout(t, "package main\n"), port: freePort(t), stdout: &stdout, stderr: &stderr}.run(t.Context())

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

	ready := func(http.ResponseWriter, *http.Request) {}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答できる状態になれば、サーバの出力を見せずに止めて返る", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			logPath := filepath.Join(t.TempDir(), "server.log")
			check := bootCheck{root: t.TempDir(), port: respond(t, ready), stdout: &stdout}

			require.NoError(t, check.boot(t.Context(), logPath, "sh", "-c", "echo started; exec sleep 60"))
			assert.Equal(t, "Readiness check OK (HTTP 200)\n", stdout.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サーバが先に終わったら、標準出力と標準エラー出力の両方を見せて失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			logPath := filepath.Join(t.TempDir(), "server.log")
			check := bootCheck{root: t.TempDir(), port: freePort(t), stdout: &stdout}

			err := check.boot(t.Context(), logPath, "sh", "-c", "echo to-stdout; echo to-stderr >&2; exit 1")

			require.ErrorIs(t, err, errNotReady)
			assert.True(t, strings.HasSuffix(stdout.String(), "to-stdout\nto-stderr\n"), stdout.String())
		})

		t.Run("起動できないコマンドなら、応答を待たずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			logPath := filepath.Join(t.TempDir(), "server.log")
			check := bootCheck{root: t.TempDir(), port: freePort(t), stdout: &stdout}

			require.ErrorIs(t, check.boot(t.Context(), logPath, filepath.Join(t.TempDir(), "missing")), os.ErrNotExist)
			assert.Empty(t, stdout.String())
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

			srv := &server{exited: make(chan struct{})}
			assert.True(t, srv.alive())

			close(srv.exited)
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

				start := time.Now()

				assert.False(t, waitReady(ctx, alive, func(context.Context) bool { return false }, &out))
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

			assert.False(t, probeReady(t.Context(), freePort(t)))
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

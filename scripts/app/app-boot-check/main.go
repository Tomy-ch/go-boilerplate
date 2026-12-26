// Package main は、API サーバをビルドして起動し、応答できる状態になるかを確かめるツール。
//
//	app-boot-check    環境変数 PORT で待ち受けるサーバの /ready が 200 を返せば 0 で終える
//
// サーバの出力は、失敗したときだけ標準出力へ出す。
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	// readyAttempts は、応答を確かめる回数の上限。
	readyAttempts = 30
	// retryInterval は、応答を確かめられなかった後に待つ時間。
	retryInterval = 2 * time.Second
	// probeTimeout は、1 回の確認にかける時間の上限。
	probeTimeout = 2 * time.Second
	// stopGrace は、終了を求めてから強制終了するまでの猶予。
	stopGrace = 2 * time.Second
)

var (
	// errNotReady は、サーバが応答できる状態にならなかったことを表す。
	errNotReady = xerrors.New("Readiness check failed")
	// errPortInUse は、サーバを起動する前から、別のプロセスが応えていることを表す。
	errPortInUse = xerrors.New("another process already answers /ready on the port")
)

// bootCheck は、起動の確認 1 回分の設定。
type bootCheck struct {
	root   string
	port   string
	stdout io.Writer
	stderr io.Writer
}

// server は、起動したサーバのプロセス。
type server struct {
	process *os.Process
	exited  chan struct{}
}

func main() {
	check := bootCheck{root: ".", port: os.Getenv("PORT"), stdout: os.Stdout, stderr: os.Stderr}

	os.Exit(check.run(context.Background()))
}

// run は、サーバをビルドして起動を確かめ、プロセスの終了コードを返します。
func (c bootCheck) run(ctx context.Context) int {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	dir, err := os.MkdirTemp("", "app-boot-check-")
	if err != nil {
		_, _ = fmt.Fprintln(c.stderr, err)

		return 1
	}

	binary := filepath.Join(dir, "server")

	if err := c.build(ctx, binary); err != nil {
		_, _ = fmt.Fprintln(c.stderr, err)

		return 1
	}

	if err := c.boot(ctx, filepath.Join(dir, "server.log"), binary, "serve"); err != nil {
		_, _ = fmt.Fprintln(c.stderr, err)

		return 1
	}

	return 0
}

// build は、サーバの実行ファイルを binary へ作ります。
func (c bootCheck) build(ctx context.Context, binary string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/") //nolint:gosec // binary はこのツールが作る一時フォルダの中
	cmd.Dir = c.root
	cmd.Stdout = c.stdout
	cmd.Stderr = c.stderr

	return xerrors.Wrap(cmd.Run(), "go build ./cmd/")
}

// boot は、command を起動して応答できる状態になるまで待ち、結果によらず止めてから返ります。
// 応答できる状態にならなければ、サーバの出力を c.stdout へ出してエラーを返します。
func (c bootCheck) boot(ctx context.Context, logPath string, command ...string) error {
	if probeReady(ctx, c.port) {
		return errPortInUse
	}

	log, err := os.Create(logPath) //nolint:gosec // logPath はこのツールが作る一時フォルダの中
	if err != nil {
		return xerrors.Wrap(err, "create server log")
	}
	defer func() { _ = log.Close() }()

	serverCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	srv, err := startServer(serverCtx, c.root, log, command...)
	if err != nil {
		return err
	}

	defer func() {
		cancel()
		<-srv.exited
	}()

	probe := func(ctx context.Context) bool { return probeReady(ctx, c.port) }
	if waitReady(ctx, srv.alive, probe, c.stdout) {
		return nil
	}

	output, err := os.ReadFile(logPath) //nolint:gosec // logPath はこのツールが作る一時フォルダの中
	if err != nil {
		return xerrors.Wrap(err, "read server log")
	}

	if _, err := c.stdout.Write(output); err != nil {
		return xerrors.Wrap(err, "write server log")
	}

	return errNotReady
}

// startServer は、command を dir で起動し、標準出力と標準エラー出力を log へ書かせます。
// ctx が終わると終了を求め、stopGrace を過ぎても残っていれば強制終了します。
func startServer(ctx context.Context, dir string, log *os.File, command ...string) (*server, error) {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...) //nolint:gosec // 走らせるコマンドは、このツールかテストが決める
	cmd.Dir = dir
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace

	if err := cmd.Start(); err != nil {
		return nil, xerrors.Wrap(err, "start server")
	}

	srv := &server{process: cmd.Process, exited: make(chan struct{})}

	go func() {
		defer close(srv.exited)

		_ = cmd.Wait()
	}()

	return srv, nil
}

// alive は、プロセスがまだ終わっていないかを返します。exited は終了から少し遅れて閉じるため、プロセスに直接確かめます。
func (s *server) alive() bool {
	return s.process.Signal(syscall.Signal(0)) == nil
}

// waitReady は、応答できる状態になったかを返します。alive が false を返したら、残りの回数を待たずに諦めます。
// probe に応えたのが別のプロセスのこともあるため、成功と見なすのは、その後も alive が true のときだけです。
func waitReady(ctx context.Context, alive func() bool, probe func(context.Context) bool, out io.Writer) bool {
	for attempt := 1; attempt <= readyAttempts; attempt++ {
		if ctx.Err() != nil || !alive() {
			return false
		}

		if probe(ctx) && alive() {
			_, _ = fmt.Fprintln(out, "Readiness check OK (HTTP 200)")

			return true
		}

		_, _ = fmt.Fprintf(out, "Waiting for server (%d/%d)\n", attempt, readyAttempts)

		select {
		case <-ctx.Done():
		case <-time.After(retryInterval):
		}
	}

	return false
}

// probeReady は、port の /ready が 200 を返し、本文を最後まで読めたかを返します。
// リダイレクトは追いません。port が空なら、既定の 80 番に問い合わせずに false を返します。
func probeReady(ctx context.Context, port string) bool {
	if port == "" {
		return false
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", port)+"/ready", http.NoBody)
	if err != nil {
		return false
	}

	res, err := newProbeClient().Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = res.Body.Close() }()

	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		return false
	}

	return res.StatusCode == http.StatusOK
}

// newProbeClient は、probeTimeout で諦め、リダイレクトを追わない HTTP のクライアントを返します。
func newProbeClient() *http.Client {
	return &http.Client{
		Timeout:       probeTimeout,
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

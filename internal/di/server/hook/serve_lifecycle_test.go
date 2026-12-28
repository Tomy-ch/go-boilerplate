package hook

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"
)

var (
	errParticipant = xerrors.New("participant failed")
	errTeardown    = xerrors.New("teardown failed")
	errRunnerStop  = xerrors.New("runner stop failed")
	errStopping    = xerrors.New("stop requested")
	errExpired     = xerrors.New("stop grace expired")
)

// callLog は、参加者・HTTP・起動の失敗の通知の呼び出し順を記録します。
type callLog struct {
	mu    sync.Mutex
	calls []string
}

// fakeGrace は、停止を求められたか・期限に達したかを直接決められる [StopGrace] です。
type fakeGrace struct {
	calls *callLog
	// notified は、Fail が受け取ったエラーです。
	notified      []error
	stopRequested error
	// afterAsk は、StopRequested に 1 回答えた直後に stopRequested になる値です。
	afterAsk error
	expired  error
}

// fixture は、テスト対象の serveLifecycle と、呼び出し順・ログ件数・通知の記録を持ちます。
type fixture struct {
	lc  *serveLifecycle
	log *callLog
	// logCount は、msg のログの件数を返します。
	logCount func(msg string) int
	grace    *fakeGrace
}

// pipeListener は、メモリ上の接続を受け付ける [net.Listener] です。閉じた後は、新しい接続を断ります。
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	close  func()
}

// response は、クライアントが受け取った応答です。
type response struct {
	status int
	body   string
	err    error
}

func (c *callLog) add(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.calls = append(c.calls, name)
}

func (c *callLog) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.calls = nil
}

func (c *callLog) get() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]string(nil), c.calls...)
}

func (g *fakeGrace) Fail(err error) {
	g.calls.add("notify")
	g.notified = append(g.notified, err)
}

func (g *fakeGrace) StopRequested() error {
	answer := g.stopRequested
	if g.afterAsk != nil {
		g.stopRequested = g.afterAsk
	}

	return answer
}

func (g *fakeGrace) Expired() error { return g.expired }

func newPipeListener() *pipeListener {
	closed := make(chan struct{})

	return &pipeListener{conns: make(chan net.Conn), closed: closed, close: sync.OnceFunc(func() { close(closed) })}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.close()

	return nil
}

func (*pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	client, server := net.Pipe()

	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// getAfter は、wait の後にリクエストを 1 件送ります。
func (l *pipeListener) getAfter(t *testing.T, wait time.Duration) <-chan response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://serve.test/", nil)
	require.NoError(t, err)

	client := &http.Client{Transport: &http.Transport{DialContext: l.dial, DisableKeepAlives: true}}
	got := make(chan response, 1)

	go func() {
		time.Sleep(wait)

		resp, err := client.Do(req)
		if err != nil {
			got <- response{err: err}

			return
		}

		defer func() { _ = resp.Body.Close() }()

		body, err := io.ReadAll(resp.Body)
		got <- response{status: resp.StatusCode, body: string(body), err: err}
	}()

	return got
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	logger, logs := logging.NewObservedTestLogger(t)
	calls := &callLog{}
	grace := &fakeGrace{calls: calls}

	return &fixture{
		lc: &serveLifecycle{
			log:       logger,
			grace:     grace,
			httpStart: func(context.Context) error { calls.add("http.start"); return nil },
			httpStop:  func(context.Context) error { calls.add("http.stop"); return nil },
		},
		log:      calls,
		grace:    grace,
		logCount: func(msg string) int { return logs.FilterMessage(msg).Len() },
	}
}

func (f *fixture) probe(name string, err error) StartupProbe {
	return StartupProbe{Name: name, Probe: func(context.Context) error { f.log.add("probe." + name); return err }}
}

func (f *fixture) provisioner(name string, provisionErr, teardownErr error) Provisioner {
	return Provisioner{
		Name:      name,
		Provision: func(context.Context) error { f.log.add("provision." + name); return provisionErr },
		Teardown:  func(context.Context) error { f.log.add("teardown." + name); return teardownErr },
	}
}

func (f *fixture) runner(name string) boundRunner {
	start, stop := lifecycle.SupervisedRunner{
		OnStartAux: func(context.Context) error { f.log.add("runner.start." + name); return nil },
		Body:       func(ctx context.Context) { <-ctx.Done() },
		OnStopAux:  func(context.Context) { f.log.add("runner.stop." + name) },
	}.Bind()

	return boundRunner{name: name, start: start, stop: stop}
}

func (f *fixture) drainer(name string, err error) Drainer {
	return Drainer{Name: name, Drain: func(context.Context) error { f.log.add("drain." + name); return err }}
}

// serveHTTP は、応答に took かかる本物の HTTP サーバーを起動し、f の停止につなぎます。synctest の中で呼びます。
func (f *fixture) serveHTTP(t *testing.T, took time.Duration) *pipeListener {
	t.Helper()

	ln := newPipeListener()
	srv := &http.Server{
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(took)
			_, _ = io.WriteString(w, "done")
		}),
	}

	go func() { _ = srv.Serve(ln) }()

	t.Cleanup(func() {
		_ = srv.Close()

		time.Sleep(2 * took) // テストが途中で失敗しても、残ったリクエストが終わるまで仮の時計を進める
	})

	f.lc.httpStop = newStopServerFunc(srv, f.lc.log, config.NewOperatingSystemConfig(config.MockConfigForTest(t)))

	return ln
}

func newCallerHooksIn(t *testing.T) (HTTPServerHooksIn, func() []string) {
	t.Helper()

	logger, emitted := newCallerLogger(t)
	cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Server.Port = 0 })
	srvCfg := config.NewServerConfig(cfg)
	_, srv := newTestHTTPServer(t, srvCfg)
	t.Cleanup(func() { _ = srv.Close() })

	return HTTPServerHooksIn{
		Srv: srv, Log: logger, AppCfg: config.NewApplicationConfig(cfg), SecCfg: config.NewSecurityConfig(cfg),
		SrvCfg: srvCfg, OSCfg: config.NewOperatingSystemConfig(cfg),
		Grace: &fakeGrace{calls: &callLog{}},
	}, emitted
}

func Test_newServeLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参加者は種類ごとに渡した順で引き継がれ、Runner は自分の Bind 済み start / stop を持つ", func(t *testing.T) {
			t.Parallel()

			log, _ := logging.NewObservedTestLogger(t)
			started := []string{}
			in := HTTPServerHooksIn{
				Log: log,
				Runners: []Runner{
					{Name: "a", Runner: lifecycle.SupervisedRunner{OnStartAux: func(context.Context) error {
						started = append(started, "a")
						return nil
					}}},
					{Name: "b", Runner: lifecycle.SupervisedRunner{OnStartAux: func(context.Context) error {
						started = append(started, "b")
						return nil
					}}},
				},
				Startup:      []StartupProbe{{Name: "p", Probe: func(context.Context) error { return nil }}},
				Provisioners: []Provisioner{{Name: "lease"}, {Name: "inbox"}},
				Drainers:     []Drainer{{Name: "sse"}},
			}
			// newStartServerFunc / newStopServerFunc は nil の *http.Server でもクロージャを作るだけなので、ここでは呼ばない。
			lc := newServeLifecycle(in)

			require.Len(t, lc.runners, 2)
			assert.Equal(t, "a", lc.runners[0].name)
			require.NoError(t, lc.runners[1].start(t.Context()))
			require.NoError(t, lc.runners[1].stop(t.Context()))
			assert.Equal(t, []string{"b"}, started, "runners[1] の start は b の Runner に結び付いている")
			assert.Len(t, lc.startup, 1)
			assert.Equal(t, []string{"lease", "inbox"}, []string{lc.provisioners[0].Name, lc.provisioners[1].Name})
			assert.Equal(t, "sse", lc.drainers[0].Name)
			assert.NotNil(t, lc.httpStart)
			assert.NotNil(t, lc.httpStop)
		})

		t.Run("HTTP の開始と停止のログの caller は、ログを出した関数を指す", func(t *testing.T) {
			t.Parallel()

			in, emitted := newCallerHooksIn(t)
			lc := newServeLifecycle(in)

			require.NoError(t, lc.start(t.Context()))
			require.NoError(t, lc.stop(t.Context()))
			assert.Equal(t, []string{
				"info server.Start: http started (http_server_hook.go newStartServerFunc)",
				"info server.Stop: http stopping (http_server_hook.go newStopServerFunc)",
			}, emitted())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止のときの参加者の失敗のログの caller は、ログを出した関数を指す", func(t *testing.T) {
			t.Parallel()

			in, emitted := newCallerHooksIn(t)
			in.Drainers = []Drainer{{Name: "sse", Drain: func(context.Context) error { return errParticipant }}}
			in.Provisioners = []Provisioner{{Name: "lease", Teardown: func(context.Context) error { return errTeardown }}}
			lc := newServeLifecycle(in)
			lc.runners = []boundRunner{{name: "consumer", stop: func(context.Context) error { return errRunnerStop }}}

			require.Error(t, lc.stop(t.Context()))
			assert.Equal(t, []string{
				"error server.Lifecycle: serve drainer failed (serve_lifecycle.go stop)",
				"error server.Lifecycle: serve runner failed to stop (serve_lifecycle.go stopRunners)",
				"error server.Lifecycle: serve provisioner failed to tear down (serve_lifecycle.go teardown)",
				"info server.Stop: http stopping (http_server_hook.go newStopServerFunc)",
			}, emitted())
		})

		t.Run("起動に失敗して片付けるときのログの caller も、ログを出した関数を指す", func(t *testing.T) {
			t.Parallel()

			in, emitted := newCallerHooksIn(t)
			in.Provisioners = []Provisioner{{
				Name:      "lease",
				Provision: func(context.Context) error { return nil },
				Teardown:  func(context.Context) error { return errTeardown },
			}}
			lc := newServeLifecycle(in)
			lc.runners = []boundRunner{
				{
					name:  "consumer",
					start: func(context.Context) error { return nil },
					stop:  func(context.Context) error { return errRunnerStop },
				},
				{name: "poller", start: func(context.Context) error { return errParticipant }},
			}

			require.ErrorIs(t, lc.start(t.Context()), errParticipant)
			assert.Equal(t, []string{
				"error server.Lifecycle: serve runner failed to stop (serve_lifecycle.go stopRunners)",
				"error server.Lifecycle: serve provisioner failed to tear down (serve_lifecycle.go teardown)",
			}, emitted())
		})
	})
}

func Test_serveLifecycle_start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("到達確認 → resource 作成 → 常駐処理 → HTTP listen の順に起動する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.startup = []StartupProbe{f.probe("store", nil)}
			f.lc.provisioners = []Provisioner{f.provisioner("lease", nil, nil), f.provisioner("inbox", nil, nil)}
			f.lc.runners = []boundRunner{f.runner("consumer")}

			require.NoError(t, f.lc.start(t.Context()))
			assert.Equal(
				t,
				[]string{"probe.store", "provision.lease", "provision.inbox", "runner.start.consumer", "http.start"},
				f.log.get(),
			)
		})

		t.Run("参加者がゼロなら HTTP listen だけ", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			require.NoError(t, f.lc.start(t.Context()))
			assert.Equal(t, []string{"http.start"}, f.log.get())
			assert.Empty(t, f.grace.notified)
		})

		t.Run("確かめた直後に停止を求められても、確かめ直さずに HTTP を開く", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.grace.afterAsk = errStopping

			require.NoError(t, f.lc.start(t.Context()))
			assert.Equal(t, []string{"http.start"}, f.log.get())
		})

		t.Run("HTTP を開く前に停止を求められていれば、参加者の起動を終えてから HTTP を開かず逆順に片付け、理由をそのまま返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			first := f.provisioner("lease", nil, nil)
			first.Provision = func(context.Context) error {
				f.log.add("provision.lease")
				f.grace.stopRequested = errStopping

				return nil
			}
			f.lc.provisioners = []Provisioner{first, f.provisioner("inbox", nil, nil)}
			f.lc.runners = []boundRunner{f.runner("consumer")}

			assert.Same(t, errStopping, f.lc.start(t.Context()))
			assert.Equal(t, []string{
				"provision.lease", "provision.inbox", "runner.start.consumer",
				"runner.stop.consumer", "teardown.inbox", "teardown.lease",
			}, f.log.get())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止を求められてやめた後の片付けの失敗は、通知して理由と一緒に返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.grace.stopRequested = errStopping
			f.lc.provisioners = []Provisioner{f.provisioner("inbox", nil, errTeardown)}

			err := f.lc.start(t.Context())
			require.ErrorIs(t, err, errStopping)
			require.ErrorIs(t, err, errTeardown)
			assert.Equal(t, []string{"provision.inbox", "teardown.inbox", "notify"}, f.log.get())
		})

		t.Run("到達確認の失敗は何も作らずに失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.startup = []StartupProbe{f.probe("store", errParticipant)}
			f.lc.provisioners = []Provisioner{f.provisioner("inbox", nil, nil)}

			err := f.lc.start(t.Context())
			require.ErrorIs(t, err, errParticipant)
			assert.Contains(t, err.Error(), "startup probe store")
			assert.Equal(t, []string{"probe.store", "notify"}, f.log.get())
		})

		t.Run("resource 作成の失敗は作成済みの参加者を逆順に片付けてから失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.provisioners = []Provisioner{
				f.provisioner(
					"lease",
					nil,
					nil,
				), f.provisioner("inbox", errParticipant, nil), f.provisioner("never", nil, nil),
			}

			err := f.lc.start(t.Context())
			require.ErrorIs(t, err, errParticipant)
			assert.Equal(t, []string{"provision.lease", "provision.inbox", "notify", "teardown.lease"}, f.log.get())
		})

		t.Run("常駐処理の起動失敗は起動済みの常駐処理と resource を逆順に片付けてから失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.provisioners = []Provisioner{f.provisioner("lease", nil, nil), f.provisioner("inbox", nil, nil)}
			bad := boundRunner{
				name:  "consumer",
				start: func(context.Context) error { f.log.add("runner.start.consumer"); return errParticipant },
				stop:  func(context.Context) error { f.log.add("runner.stop.consumer"); return nil },
			}
			f.lc.runners = []boundRunner{f.runner("heartbeat"), bad, f.runner("never")}

			err := f.lc.start(t.Context())
			require.ErrorIs(t, err, errParticipant)
			assert.Contains(t, err.Error(), "serve runner consumer failed to start")
			assert.Equal(t, []string{
				"provision.lease", "provision.inbox", "runner.start.heartbeat", "runner.start.consumer",
				"notify", "runner.stop.heartbeat", "teardown.inbox", "teardown.lease",
			}, f.log.get())
		})

		t.Run("HTTP listen の失敗は常駐処理を止め resource を片付けてから失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.httpStart = func(context.Context) error { f.log.add("http.start"); return errParticipant }
			f.lc.provisioners = []Provisioner{f.provisioner("lease", nil, nil), f.provisioner("inbox", nil, nil)}
			f.lc.runners = []boundRunner{f.runner("heartbeat"), f.runner("consumer")}

			err := f.lc.start(t.Context())
			require.ErrorIs(t, err, errParticipant)
			assert.Equal(t, []string{
				"provision.lease", "provision.inbox", "runner.start.heartbeat", "runner.start.consumer", "http.start",
				"notify", "runner.stop.consumer", "runner.stop.heartbeat", "teardown.inbox", "teardown.lease",
			}, f.log.get())
		})
	})
}

func Test_serveLifecycle_startInOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動を終えた参加者の数を種類ごとに返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			noop := func(context.Context) error { return nil }
			f.lc.provisioners = []Provisioner{f.provisioner("lease", nil, nil), f.provisioner("inbox", nil, nil)}
			f.lc.runners = []boundRunner{{name: "consumer", start: noop, stop: noop}}

			progress, err := f.lc.startInOrder(t.Context())
			require.NoError(t, err)
			assert.Equal(t, startProgress{provisioned: 2, runners: 1}, progress)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("到達確認の途中で context が終わったら、次の到達確認をしない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			last := StartupProbe{Name: "last", Probe: func(context.Context) error { cancel(); return nil }}
			f.lc.startup = []StartupProbe{last, f.probe("never", nil)}

			_, err := f.lc.startInOrder(ctx)
			require.ErrorIs(t, err, context.Canceled)
			assert.Empty(t, f.log.get())
		})

		t.Run("最後の resource 作成で context が終わったら、常駐処理を始めない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			last := f.provisioner("last", nil, nil)
			last.Provision = func(context.Context) error { cancel(); return nil }
			f.lc.provisioners = []Provisioner{last}
			f.lc.runners = []boundRunner{f.runner("never")}

			progress, err := f.lc.startInOrder(ctx)
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, startProgress{provisioned: 1}, progress)
			assert.Empty(t, f.log.get())
		})

		t.Run("resource 作成の途中で context が終わったら、次の resource を作らない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			last := f.provisioner("last", nil, nil)
			last.Provision = func(context.Context) error { cancel(); return nil }
			f.lc.provisioners = []Provisioner{last, f.provisioner("never", nil, nil)}

			progress, err := f.lc.startInOrder(ctx)
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, startProgress{provisioned: 1}, progress)
			assert.Empty(t, f.log.get())
		})
	})
}

func Test_serveLifecycle_startHTTP(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTTP を起動する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			require.NoError(t, f.lc.startHTTP(t.Context()))
			assert.Equal(t, []string{"http.start"}, f.log.get())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTTP の起動の失敗を、HTTP の失敗と分かる形で返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.httpStart = func(context.Context) error { return errParticipant }

			err := f.lc.startHTTP(t.Context())
			require.ErrorIs(t, err, errParticipant)
			assert.Contains(t, err.Error(), "serve http failed to start")
		})

		t.Run("context が終わっていれば、HTTP を起動しない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, f.lc.startHTTP(ctx), context.Canceled)
			assert.Empty(t, f.log.get())
		})
	})
}

func Test_serveLifecycle_callUnlessDone(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("context が有効なら呼ぶ", func(t *testing.T) {
			t.Parallel()

			called := false

			require.NoError(t, newFixture(t).lc.callUnlessDone(t.Context(), func(context.Context) error { called = true; return nil }))
			assert.True(t, called)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼んだ先の失敗を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, newFixture(t).lc.callUnlessDone(t.Context(), func(context.Context) error { return errParticipant }), errParticipant)
		})

		t.Run("context が終わっていれば呼ばずにその理由を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			called := false

			err := newFixture(t).lc.callUnlessDone(ctx, func(context.Context) error { called = true; return nil })
			require.ErrorIs(t, err, context.Canceled)
			assert.False(t, called)
		})

		t.Run("context が有効でも、猶予の期限に達していれば呼ばずにその理由を返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.grace.expired = errExpired
			called := false

			err := f.lc.callUnlessDone(t.Context(), func(context.Context) error { called = true; return nil })
			require.ErrorIs(t, err, errExpired)
			assert.False(t, called)
		})
	})
}

func Test_serveLifecycle_rollback(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動の context の終了が、停止と片付けにも伝わる", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			f.lc.provisioners = []Provisioner{{Name: "inbox", Teardown: func(ctx context.Context) error { return ctx.Err() }}}
			f.lc.runners = []boundRunner{{name: "consumer", stop: func(ctx context.Context) error { return ctx.Err() }}}

			require.ErrorIs(t, f.lc.rollback(ctx, startProgress{provisioned: 1, runners: 1}, errParticipant), errParticipant)
			require.Len(t, f.grace.notified, 2)
			require.ErrorIs(t, f.grace.notified[0], context.Canceled)
			require.ErrorIs(t, f.grace.notified[1], context.Canceled)
		})

		t.Run("片付けが失敗しても続け、元の失敗とすべての片付けの失敗を返し、片付けの失敗を 1 件ずつ通知する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.provisioners = []Provisioner{f.provisioner("lease", nil, nil), f.provisioner("inbox", nil, errTeardown)}
			f.lc.runners = []boundRunner{{name: "bad", stop: func(context.Context) error {
				f.log.add("runner.stop.bad")

				return errRunnerStop
			}}}

			err := f.lc.rollback(t.Context(), startProgress{provisioned: 2, runners: 1}, errParticipant)

			require.ErrorIs(t, err, errParticipant)
			require.ErrorIs(t, err, errRunnerStop)
			require.ErrorIs(t, err, errTeardown)
			require.Len(t, f.grace.notified, 2)
			require.ErrorIs(t, f.grace.notified[0], errRunnerStop)
			assert.Contains(t, f.grace.notified[0].Error(), "serve runner bad failed to stop")
			require.ErrorIs(t, f.grace.notified[1], errTeardown)
			assert.Contains(t, f.grace.notified[1].Error(), "serve provisioner inbox failed to tear down")
			assert.Equal(t, []string{"runner.stop.bad", "notify", "teardown.inbox", "notify", "teardown.lease"}, f.log.get())
		})
	})
}

func Test_serveLifecycle_stop(t *testing.T) {
	t.Parallel()

	// 既定の APP_SHUTDOWN_TIMEOUT と SERVER_REQUEST_TIMEOUT の組です。
	const stopTimeout, requestTimeout = 65 * time.Second, 60 * time.Second

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("drain → 常駐処理の停止 → resource の片付け → HTTP shutdown の順で、drain が終わるまで shutdown は始まらない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			drained := false
			f.lc.drainers = []Drainer{{Name: "sse", Drain: func(context.Context) error {
				f.log.add("drain.sse")
				drained = true

				return nil
			}}}
			f.lc.httpStop = func(context.Context) error {
				assert.True(t, drained, "HTTP shutdown は drain の完了後")
				f.log.add("http.stop")

				return nil
			}
			f.lc.provisioners = []Provisioner{f.provisioner("lease", nil, nil), f.provisioner("inbox", nil, nil)}
			f.lc.runners = []boundRunner{f.runner("heartbeat"), f.runner("consumer")}
			require.NoError(t, f.lc.start(t.Context()))
			f.log.reset()

			require.NoError(t, f.lc.stop(t.Context()))
			assert.Equal(t, []string{
				"drain.sse", "runner.stop.consumer", "runner.stop.heartbeat", "teardown.inbox", "teardown.lease", "http.stop",
			}, f.log.get())
		})

		t.Run("参加者の停止の途中に届いたリクエストも受け付け、猶予のうちに終わるなら、応答を返し終えてから戻る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				got := f.serveHTTP(t, requestTimeout).getAfter(t, 4*time.Second)
				f.lc.drainers = []Drainer{{Name: "sse", Drain: func(context.Context) error { time.Sleep(10 * time.Second); return nil }}}

				ctx, cancel := context.WithTimeout(t.Context(), stopTimeout)
				defer cancel()

				began := time.Now()
				require.NoError(t, f.lc.stop(ctx))
				elapsed := time.Since(began)
				assert.GreaterOrEqual(t, elapsed, 4*time.Second+requestTimeout)
				assert.Less(t, elapsed, stopTimeout)
				assert.Equal(t, response{status: http.StatusOK, body: "done"}, <-got)
			})
		})

		t.Run("参加者がゼロなら HTTP shutdown だけ", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			require.NoError(t, f.lc.stop(t.Context()))
			assert.Equal(t, []string{"http.stop"}, f.log.get())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("drain と片付けの失敗は記録して続け、まとめて返す。HTTP shutdown は必ず呼ぶ", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.drainers = []Drainer{f.drainer("sse", errParticipant)}
			f.lc.provisioners = []Provisioner{f.provisioner("inbox", nil, errTeardown)}
			f.lc.runners = []boundRunner{{name: "bad", start: func(context.Context) error { return nil }, stop: func(context.Context) error {
				f.log.add("runner.stop.bad")

				return errRunnerStop
			}}}

			err := f.lc.stop(t.Context())
			require.ErrorIs(t, err, errParticipant)
			require.ErrorIs(t, err, errRunnerStop, "常駐処理の停止失敗も返す")
			require.ErrorIs(t, err, errTeardown, "片付けの失敗も返す")
			assert.Equal(t, []string{"drain.sse", "runner.stop.bad", "teardown.inbox", "http.stop"}, f.log.get())
			assert.Equal(t, 1, f.logCount("serve drainer failed"))
			assert.Equal(t, 1, f.logCount("serve provisioner failed to tear down"))
		})

		t.Run("猶予が尽きて常駐処理が残っていても、その context を取り消してから、終わった context で片付ける", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			running := make(chan context.Context, 1)
			release := make(chan struct{})
			defer close(release)

			start, stop := lifecycle.SupervisedRunner{Body: func(ctx context.Context) {
				running <- ctx
				<-release
			}}.Bind()
			require.NoError(t, start(t.Context()))
			runCtx := <-running
			require.NoError(t, runCtx.Err())

			var runErr, teardownErr error
			f.lc.runners = []boundRunner{{name: "consumer", start: start, stop: stop}}
			f.lc.provisioners = []Provisioner{{Name: "inbox", Teardown: func(ctx context.Context) error {
				runErr, teardownErr = runCtx.Err(), ctx.Err()

				return nil
			}}}

			expired, cancel := context.WithCancel(t.Context())
			cancel()
			stopped := make(chan error, 1)
			go func() { stopped <- f.lc.stop(expired) }()
			select {
			case err := <-stopped:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				require.FailNow(t, "猶予が尽きても停止が戻らない")
			}
			require.ErrorIs(t, runErr, context.Canceled)
			require.ErrorIs(t, teardownErr, context.Canceled)
		})

		t.Run("参加者の停止の途中に届いたリクエストが終わる前に猶予が尽きると、HTTP の受け付けを閉じ、待たずにその理由を返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				ln := f.serveHTTP(t, requestTimeout)
				got := ln.getAfter(t, 6*time.Second)
				f.lc.drainers = []Drainer{{Name: "sse", Drain: func(ctx context.Context) error { <-ctx.Done(); return nil }}}

				ctx, cancel := context.WithTimeout(t.Context(), stopTimeout)
				defer cancel()

				began := time.Now()
				require.ErrorIs(t, f.lc.stop(ctx), context.DeadlineExceeded)
				assert.Equal(t, stopTimeout, time.Since(began))
				assert.Empty(t, got, "リクエストはまだ処理中")

				select {
				case <-ln.closed:
				default:
					assert.Fail(t, "HTTP の受け付けが閉じていない")
				}

				assert.Equal(t, response{status: http.StatusOK, body: "done"}, <-got)
			})
		})

		t.Run("HTTP shutdown の失敗は返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.httpStop = func(context.Context) error { return errParticipant }

			require.ErrorIs(t, f.lc.stop(t.Context()), errParticipant)
		})
	})
}

func Test_serveLifecycle_stopRunners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭 n 個を逆順に止め、失敗は記録する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			failing := boundRunner{
				name:  "bad",
				start: func(context.Context) error { return nil },
				stop: func(context.Context) error {
					f.log.add("runner.stop.bad")

					return errParticipant
				},
			}
			f.lc.runners = []boundRunner{f.runner("a"), failing, f.runner("never")}
			require.NoError(t, f.lc.runners[0].start(t.Context()))

			var errs []error
			f.lc.stopRunners(t.Context(), 2, func(err error) { errs = append(errs, err) })

			assert.Len(t, errs, 1)
			assert.Equal(t, []string{"runner.start.a", "runner.stop.bad", "runner.stop.a"}, f.log.get())
			assert.Equal(t, 1, f.logCount("serve runner failed to stop"))
		})
	})
}

func Test_serveLifecycle_teardown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭 n 個を逆順に片付け、失敗は記録する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.lc.provisioners = []Provisioner{
				f.provisioner("a", nil, errParticipant),
				f.provisioner("b", nil, nil),
				f.provisioner("never", nil, nil),
			}

			var errs []error
			f.lc.teardown(t.Context(), 2, func(err error) { errs = append(errs, err) })

			assert.Len(t, errs, 1)
			assert.Equal(t, []string{"teardown.b", "teardown.a"}, f.log.get())
			assert.Equal(t, 1, f.logCount("serve provisioner failed to tear down"))
		})
	})
}

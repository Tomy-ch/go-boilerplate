package pgrelay

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"sync"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeUpstream struct {
	ln       net.Listener
	mu       sync.Mutex
	received [][]byte
	accepted chan net.Conn
}

func putLength(b []byte, n int) {
	if n < 0 || n > math.MaxInt32 {
		panic("message length out of range")
	}
	binary.BigEndian.PutUint32(b, uint32(n))
}

func startupMessage(code uint32, body []byte) []byte {
	msg := make([]byte, 8+len(body))
	putLength(msg[:4], len(msg))
	binary.BigEndian.PutUint32(msg[4:8], code)
	copy(msg[8:], body)
	return msg
}

func frontendMessage(typ byte, body []byte) []byte {
	msg := make([]byte, 5+len(body))
	msg[0] = typ
	putLength(msg[1:5], 4+len(body))
	copy(msg[5:], body)
	return msg
}

func queryMessage(sql string) []byte {
	return frontendMessage('Q', append([]byte(sql), 0))
}

func startFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	u := &fakeUpstream{ln: ln, accepted: make(chan net.Conn, 4)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u.accepted <- c
			go func() {
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						u.mu.Lock()
						u.received = append(u.received, append([]byte(nil), buf[:n]...))
						u.mu.Unlock()
						_, _ = c.Write([]byte("ok"))
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return u
}

func (u *fakeUpstream) bytes() []byte {
	u.mu.Lock()
	defer u.mu.Unlock()
	var all []byte
	for _, b := range u.received {
		all = append(all, b...)
	}
	return all
}

func startTestRelay(t *testing.T, u *fakeUpstream) *Relay {
	t.Helper()
	r, err := StartRelay(context.Background(), u.ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func dialRelay(t *testing.T, r *Relay) net.Conn {
	t.Helper()
	var d net.Dialer
	c, err := d.DialContext(context.Background(), "tcp", r.Addr())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func requireClosed(t *testing.T, c net.Conn) {
	t.Helper()
	require.NoError(t, c.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err := c.Read(make([]byte, 1))
	require.Error(t, err)
	var netErr net.Error
	assert.False(t, xerrors.As(err, &netErr) && netErr.Timeout(), "閉じられないまま、読み取りの期限が切れた")
}

func readN(t *testing.T, c net.Conn, n int) []byte {
	t.Helper()
	require.NoError(t, c.SetReadDeadline(time.Now().Add(5*time.Second)))
	buf := make([]byte, n)
	_, err := io.ReadFull(c, buf)
	require.NoError(t, err)
	return buf
}

func connectThroughRelay(t *testing.T, r *Relay) net.Conn {
	t.Helper()
	c := dialRelay(t, r)
	_, err := c.Write(startupMessage(196608, []byte("user\x00x\x00\x00")))
	require.NoError(t, err)
	assert.Equal(t, "ok", string(readN(t, c, 2)))
	return c
}

func TestStartRelay(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ループバックの空きポートで待ち受け、上流へ中継する", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := startTestRelay(t, u)
			c := connectThroughRelay(t, r)

			_, err := c.Write(queryMessage("SELECT 1"))
			require.NoError(t, err)
			assert.Equal(t, "ok", string(readN(t, c, 2)))
		})
	})
}

func TestRelay_Addr(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ち受けているループバックのアドレスを返す", func(t *testing.T) {
			t.Parallel()
			r := startTestRelay(t, startFakeUpstream(t))
			host, _, err := net.SplitHostPort(r.Addr())
			require.NoError(t, err)
			assert.Equal(t, "127.0.0.1", host)
		})
	})
}

func TestRelay_Expect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示は登録順に 1 回ずつ使われる", func(t *testing.T) {
			t.Parallel()
			r := &Relay{directives: map[Command][]*Directive{}}
			first, second := &Directive{}, &Directive{}
			r.Expect(CommandCommit, first)
			r.Expect(CommandCommit, second)

			assert.Same(t, first, r.record(1, CommandCommit, "commit"))
			assert.Same(t, second, r.record(1, CommandCommit, "commit"))
			assert.Nil(t, r.record(1, CommandCommit, "commit"))
		})
	})
}

func TestRelay_SetForwardCancelRequests(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("転送しない設定では CancelRequest を数えるだけで上流へ接続しない", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := startTestRelay(t, u)
			r.SetForwardCancelRequests(false)

			c := dialRelay(t, r)
			_, err := c.Write(startupMessage(cancelRequestCode, make([]byte, 8)))
			require.NoError(t, err)

			requireClosed(t, c)
			assert.Equal(t, 1, r.Counts().CancelRequests)
			assert.Len(t, r.conns, 1)
		})
	})
}

func TestRelay_Events(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録した文を写しで返す", func(t *testing.T) {
			t.Parallel()
			r := &Relay{directives: map[Command][]*Directive{}}
			r.record(1, CommandBegin, "begin")

			events := r.Events()
			events[0].SQL = "changed"
			assert.Equal(t, "begin", r.Events()[0].SQL)
		})
	})
}

func TestRelay_Counts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種類ごとに数える", func(t *testing.T) {
			t.Parallel()
			r := &Relay{directives: map[Command][]*Directive{}, cancelRequests: 2}
			for _, c := range []Command{CommandBegin, CommandCommit, CommandRollback, CommandSavepoint, CommandExecute, CommandExecute, CommandOther} {
				r.record(1, c, "")
			}
			assert.Equal(t, RelayCounts{Begin: 1, Commit: 1, Rollback: 1, Savepoint: 1, Execute: 2, Other: 1, CancelRequests: 2}, r.Counts())
		})
	})
}

func TestRelay_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ち受けと中継中の接続を閉じる", func(t *testing.T) {
			t.Parallel()
			r, err := StartRelay(context.Background(), startFakeUpstream(t).ln.Addr().String())
			require.NoError(t, err)
			c := connectThroughRelay(t, r)

			require.NoError(t, r.Close())

			requireClosed(t, c)
		})

		t.Run("応答を止めたままでも、Release を待たずに閉じる", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := startTestRelay(t, u)
			d := &Directive{Action: ActionHoldResponse, Held: make(chan struct{}), Release: make(chan struct{})}
			r.Expect(CommandCommit, d)
			c := connectThroughRelay(t, r)
			_, err := c.Write(queryMessage("commit"))
			require.NoError(t, err)
			<-d.Held

			closed := make(chan struct{})
			go func() {
				defer close(closed)
				_ = r.Close()
			}()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				close(d.Release)
				t.Fatal("止めた応答を待ったまま、閉じ終わらなかった")
			}
			requireClosed(t, c)
		})
	})
}

func TestRelay_track(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じる対象として覚える", func(t *testing.T) {
			t.Parallel()
			r := &Relay{conns: map[net.Conn]struct{}{}}
			a, b := net.Pipe()
			defer func() { _ = b.Close() }()
			r.track(a)
			assert.Contains(t, r.conns, a)
		})

		t.Run("止めた後に来た接続は、覚えずにその場で閉じる", func(t *testing.T) {
			t.Parallel()
			r := &Relay{conns: map[net.Conn]struct{}{}, closed: true}
			a, b := net.Pipe()
			defer func() { _ = b.Close() }()

			r.track(a)

			assert.NotContains(t, r.conns, a)
			_, err := b.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)
		})
	})
}

func TestRelay_acceptLoop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数の接続をそれぞれ中継する", func(t *testing.T) {
			t.Parallel()
			r := startTestRelay(t, startFakeUpstream(t))
			connectThroughRelay(t, r)
			connectThroughRelay(t, r)
			assert.Equal(t, 2, r.nextConnValue())
		})
	})
}

func (r *Relay) nextConnValue() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nextConn
}

func TestRelay_dialUpstream(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上流へ接続して閉じる対象に加える", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := &Relay{upstream: u.ln.Addr().String(), conns: map[net.Conn]struct{}{}}
			c, err := r.dialUpstream()
			require.NoError(t, err)
			defer func() { _ = c.Close() }()
			assert.Contains(t, r.conns, c)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上流が待ち受けていなければ失敗する", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			addr := u.ln.Addr().String()
			require.NoError(t, u.ln.Close())
			r := &Relay{upstream: addr, conns: map[net.Conn]struct{}{}}
			_, err := r.dialUpstream()
			require.Error(t, err)
		})
	})
}

func TestRelay_serve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SSLRequest には N を返し、続く起動メッセージを中継する", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := startTestRelay(t, u)
			c := dialRelay(t, r)

			_, err := c.Write(startupMessage(sslRequestCode, nil))
			require.NoError(t, err)
			assert.Equal(t, "N", string(readN(t, c, 1)))
			_, err = c.Write(startupMessage(196608, []byte("user\x00x\x00\x00")))
			require.NoError(t, err)
			assert.Equal(t, "ok", string(readN(t, c, 2)))
		})

		t.Run("上流が接続を閉じたら、クライアントにも伝える", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			c := connectThroughRelay(t, startTestRelay(t, u))

			require.NoError(t, (<-u.accepted).Close())

			require.NoError(t, c.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, err := c.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長すぎる起動メッセージは上流へ繋がずに切る", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := startTestRelay(t, u)
			c := dialRelay(t, r)
			head := make([]byte, 8)
			binary.BigEndian.PutUint32(head[:4], maxStartupLength+1)
			_, err := c.Write(head)
			require.NoError(t, err)

			requireClosed(t, c)
			assert.Empty(t, u.accepted)
		})
	})
}

func TestRelay_forwardCancelRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CancelRequest を数えて上流へそのまま転送する", func(t *testing.T) {
			t.Parallel()
			u := startFakeUpstream(t)
			r := startTestRelay(t, u)
			msg := startupMessage(cancelRequestCode, []byte{0, 0, 0, 7, 0, 0, 0, 9})

			c := dialRelay(t, r)
			_, err := c.Write(msg)
			require.NoError(t, err)

			assert.Eventually(t, func() bool { return string(u.bytes()) == string(msg) }, 5*time.Second, 10*time.Millisecond)
			assert.Equal(t, 1, r.Counts().CancelRequests)
		})
	})
}

func TestRelay_record(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続番号と文を記録し、指示が無ければ nil", func(t *testing.T) {
			t.Parallel()
			r := &Relay{directives: map[Command][]*Directive{}}
			assert.Nil(t, r.record(3, CommandOther, "SELECT 1"))
			e := r.Events()[0]
			assert.Equal(t, 3, e.Conn)
			assert.Equal(t, "SELECT 1", e.SQL)
		})
	})
}

func newTestPump(t *testing.T) (*pump, net.Conn, net.Conn) {
	t.Helper()
	clientSide, relayClient := net.Pipe()
	relayServer, serverSide := net.Pipe()
	t.Cleanup(func() {
		for _, c := range []net.Conn{clientSide, relayClient, relayServer, serverSide} {
			_ = c.Close()
		}
	})
	p := &pump{
		relay:  &Relay{directives: map[Command][]*Directive{}, done: make(chan struct{})},
		connID: 1, client: relayClient, server: relayServer, hold: make(chan *Directive, 1),
	}
	return p, clientSide, serverSide
}

func forwardWithin(t *testing.T, p *pump, msg []byte) bool {
	t.Helper()
	result := make(chan bool, 1)
	go func() { result <- p.forward(clientFrame{typ: msg[0], msg: msg}, make(chan struct{})) }()
	select {
	case ok := <-result:
		return ok
	case <-time.After(5 * time.Second):
		t.Fatal("中継が閉じ始めても終わらなかった")
		return false
	}
}

func Test_pump_clientToServer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示の無い文はそのまま転送して記録する", func(t *testing.T) {
			t.Parallel()
			p, client, server := newTestPump(t)
			go p.clientToServer()
			msg := queryMessage("begin")

			go func() { _, _ = client.Write(msg) }()
			assert.Equal(t, msg, readN(t, server, len(msg)))
			assert.Equal(t, 1, p.relay.Counts().Begin)
		})

		t.Run("クライアントが Sync を送らずに切れても、受け取り終えたメッセージは転送する", func(t *testing.T) {
			t.Parallel()
			p, client, server := newTestPump(t)
			go p.clientToServer()
			msg := frontendMessage('B', []byte{0})

			_, err := client.Write(msg)
			require.NoError(t, err)
			require.NoError(t, client.Close())
			assert.Equal(t, msg, readN(t, server, len(msg)))
		})

		t.Run("HoldRequest は解放されるまで転送しない", func(t *testing.T) {
			t.Parallel()
			p, client, server := newTestPump(t)
			d := &Directive{Action: ActionHoldRequest, Reached: make(chan struct{}), Release: make(chan struct{})}
			p.relay.Expect(CommandRollback, d)
			go p.clientToServer()
			msg := queryMessage("rollback")

			go func() { _, _ = client.Write(msg) }()
			<-d.Reached
			require.NoError(t, server.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
			_, err := server.Read(make([]byte, 1))
			require.Error(t, err)

			close(d.Release)
			assert.Equal(t, msg, readN(t, server, len(msg)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Drop は転送せずに中継を終える", func(t *testing.T) {
			t.Parallel()
			p, client, _ := newTestPump(t)
			p.relay.Expect(CommandCommit, &Directive{Action: ActionDrop})
			done := make(chan struct{})
			go func() {
				p.clientToServer()
				close(done)
			}()

			go func() { _, _ = client.Write(queryMessage("commit")) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Drop で中継が終わらなかった")
			}
		})

		t.Run("HoldRequest の保留中にクライアントが切れたら転送せずに中継を終える", func(t *testing.T) {
			t.Parallel()
			p, client, _ := newTestPump(t)
			d := &Directive{Action: ActionHoldRequest, Reached: make(chan struct{}), Release: make(chan struct{})}
			p.relay.Expect(CommandRollback, d)
			done := make(chan struct{})
			go func() {
				p.clientToServer()
				close(done)
			}()

			_, err := client.Write(queryMessage("rollback"))
			require.NoError(t, err)
			<-d.Reached
			require.NoError(t, client.Close())
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("クライアントが切れても中継が終わらなかった")
			}
		})
	})
}

func Test_pump_forward(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指示の無い文は転送して続ける", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			msg := queryMessage("select 1")
			ok := make(chan bool, 1)

			go func() { ok <- p.forward(clientFrame{typ: 'Q', msg: msg}, make(chan struct{})) }()

			assert.Equal(t, msg, readN(t, server, len(msg)))
			assert.True(t, <-ok)
		})

		t.Run("拡張問合せのメッセージは、Sync までまとめて 1 回で書く", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			var want []byte
			for _, typ := range []byte{'B', 'D', 'E'} {
				msg := frontendMessage(typ, []byte{0})
				want = append(want, msg...)
				require.True(t, forwardWithin(t, p, msg))
			}
			syncMsg := frontendMessage('S', nil)
			want = append(want, syncMsg...)
			go p.forward(clientFrame{typ: 'S', msg: syncMsg}, make(chan struct{}))

			require.NoError(t, server.SetReadDeadline(time.Now().Add(5*time.Second)))
			buf := make([]byte, 2*len(want))
			n, err := server.Read(buf)
			require.NoError(t, err)
			assert.Equal(t, want, buf[:n])
		})

		t.Run("指示のある文に来たら、溜めたメッセージを先に書き、その文は止める", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			release := make(chan struct{})
			p.relay.Expect(CommandExecute, &Directive{Action: ActionHoldRequest, Release: release})
			bind, execute := frontendMessage('B', []byte{0}), frontendMessage('E', []byte{0})
			require.True(t, forwardWithin(t, p, bind))
			go p.forward(clientFrame{typ: 'E', msg: execute}, make(chan struct{}))

			assert.Equal(t, bind, readN(t, server, len(bind)))
			require.NoError(t, server.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
			_, err := server.Read(make([]byte, 1))
			var netErr net.Error
			require.ErrorAs(t, err, &netErr)
			assert.True(t, netErr.Timeout(), "止めた文が、解放の前に届いた")

			close(release)
			assert.Equal(t, execute, readN(t, server, len(execute)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Drop は転送せずに終える", func(t *testing.T) {
			t.Parallel()
			p, _, _ := newTestPump(t)
			p.relay.Expect(CommandCommit, &Directive{Action: ActionDrop})
			assert.False(t, p.forward(clientFrame{typ: 'Q', msg: queryMessage("commit")}, make(chan struct{})))
		})

		t.Run("HoldRequest の保留中にクライアントが切れたら転送せずに終える", func(t *testing.T) {
			t.Parallel()
			p, _, _ := newTestPump(t)
			p.relay.Expect(CommandRollback, &Directive{Action: ActionHoldRequest, Release: make(chan struct{})})
			gone := make(chan struct{})
			close(gone)
			assert.False(t, p.forward(clientFrame{typ: 'Q', msg: queryMessage("rollback")}, gone))
		})

		t.Run("止めている文は、中継が閉じ始めたら、クライアントが切れる前でも送らずに終える", func(t *testing.T) {
			t.Parallel()
			p, _, _ := newTestPump(t)
			p.relay.Expect(CommandCommit, &Directive{Action: ActionHoldRequest, Release: make(chan struct{})})
			close(p.relay.done)

			assert.False(t, forwardWithin(t, p, queryMessage("commit")))
		})

		t.Run("応答を止める指示の空きを待っている文は、中継が閉じ始めたら、送らずに終える", func(t *testing.T) {
			t.Parallel()
			p, _, _ := newTestPump(t)
			p.hold <- &Directive{}
			p.relay.Expect(CommandCommit, &Directive{Action: ActionHoldResponse, Release: make(chan struct{})})
			close(p.relay.done)

			assert.False(t, forwardWithin(t, p, queryMessage("commit")))
		})

		t.Run("上流に書けなければ終える", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			require.NoError(t, server.Close())
			assert.False(t, p.forward(clientFrame{typ: 'Q', msg: queryMessage("select 1")}, make(chan struct{})))
		})

		t.Run("溜めたメッセージを書けなくても、指示のある文を受け取ったことは知らせて終える", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			reached := make(chan struct{})
			p.relay.Expect(CommandExecute, &Directive{Action: ActionForward, Reached: reached})
			require.True(t, forwardWithin(t, p, frontendMessage('B', []byte{0})))
			require.NoError(t, server.Close())

			assert.False(t, forwardWithin(t, p, frontendMessage('E', []byte{0})))
			select {
			case <-reached:
			default:
				t.Fatal("受け取ったことを知らせなかった")
			}
		})
	})
}

func Test_pump_flush(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("溜めたメッセージが無ければ、何も書かずに続ける", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			require.NoError(t, server.Close())

			assert.True(t, p.flush())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上流に書けなければ終える", func(t *testing.T) {
			t.Parallel()
			p, _, server := newTestPump(t)
			p.batch = []byte("x")
			require.NoError(t, server.Close())

			assert.False(t, p.flush())
		})
	})
}

func Test_continuesBatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後に Sync か Flush が続くメッセージだけを溜める", func(t *testing.T) {
			t.Parallel()
			for _, typ := range []byte("PBDEC") {
				assert.True(t, continuesBatch(typ), string(typ))
			}
			for _, typ := range []byte("SHQXdcfp") {
				assert.False(t, continuesBatch(typ), string(typ))
			}
		})
	})
}

func Test_pump_serverToClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HoldResponse の応答は、受け取ったことを知らせてから止め、解放の後に渡し、渡したことを知らせる", func(t *testing.T) {
			t.Parallel()
			p, client, server := newTestPump(t)
			d := &Directive{Held: make(chan struct{}), Release: make(chan struct{}), Delivered: make(chan struct{})}
			p.hold <- d
			go p.serverToClient()

			go func() { _, _ = server.Write([]byte("Z")) }()
			require.NoError(t, client.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
			_, err := client.Read(make([]byte, 1))
			require.Error(t, err)
			<-d.Held

			close(d.Release)
			require.NoError(t, client.SetReadDeadline(time.Time{}))
			assert.Equal(t, "Z", string(readN(t, client, 1)))
			<-d.Delivered
		})

		t.Run("Delivered は、応答をクライアントが読み終えるまで知らせない", func(t *testing.T) {
			t.Parallel()
			p, client, server := newTestPump(t)
			d := &Directive{Action: ActionHoldResponse, Release: make(chan struct{}), Delivered: make(chan struct{})}
			close(d.Release)
			p.hold <- d
			go p.serverToClient()
			_, err := server.Write([]byte("ok"))
			require.NoError(t, err)

			readN(t, client, 1)
			select {
			case <-d.Delivered:
				t.Fatal("応答を渡し終える前に知らせた")
			default:
			}
			readN(t, client, 1)
			select {
			case <-d.Delivered:
			case <-time.After(5 * time.Second):
				t.Fatal("応答を渡し終えても知らせなかった")
			}
		})
	})
}

func Test_signal(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("チャネルを閉じる", func(t *testing.T) {
			t.Parallel()
			ch := make(chan struct{})
			signal(ch)
			_, open := <-ch
			assert.False(t, open)
		})

		t.Run("nil なら何もしない", func(t *testing.T) {
			t.Parallel()
			assert.NotPanics(t, func() { signal(nil) })
		})
	})
}

func Test_readStartup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長さと要求コードを読む", func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			defer func() { _ = a.Close(); _ = b.Close() }()
			msg := startupMessage(196608, []byte("x\x00"))
			go func() { _, _ = a.Write(msg) }()

			got, code, err := readStartup(b)
			require.NoError(t, err)
			assert.Equal(t, msg, got)
			assert.Equal(t, uint32(196608), code)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長さが 8 未満なら拒む", func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			defer func() { _ = a.Close(); _ = b.Close() }()
			go func() { _, _ = a.Write([]byte{0, 0, 0, 4, 0, 0, 0, 0}) }()

			_, _, err := readStartup(b)
			require.ErrorIs(t, err, errStartupTooLong)
		})

		t.Run("途中で切れたら失敗する", func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			go func() { _, _ = a.Write([]byte{0, 0}); _ = a.Close() }()

			_, _, err := readStartup(b)
			require.Error(t, err)
		})
	})
}

func Test_readMessage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種類と全体を読む", func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			defer func() { _ = a.Close(); _ = b.Close() }()
			msg := queryMessage("SELECT 1")
			go func() { _, _ = a.Write(msg) }()

			typ, got, err := readMessage(b)
			require.NoError(t, err)
			assert.Equal(t, byte('Q'), typ)
			assert.Equal(t, msg, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本体の途中で切れたら失敗する", func(t *testing.T) {
			t.Parallel()
			a, b := net.Pipe()
			go func() { _, _ = a.Write(queryMessage("SELECT 1")[:7]); _ = a.Close() }()

			_, _, err := readMessage(b)
			require.Error(t, err)
		})
	})
}

func Test_classifyMessage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単純問合せは文で分類して記録する", func(t *testing.T) {
			t.Parallel()
			cmd, sql, track := classifyMessage('Q', queryMessage("commit"))
			assert.Equal(t, CommandCommit, cmd)
			assert.Equal(t, "commit", sql)
			assert.True(t, track)
		})

		t.Run("Parse は tx 制御の文だけ記録する", func(t *testing.T) {
			t.Parallel()
			_, _, trackSelect := classifyMessage('P', frontendMessage('P', []byte("s1\x00SELECT 1\x00\x00\x00")))
			cmd, _, trackSave := classifyMessage('P', frontendMessage('P', []byte("\x00SAVEPOINT a\x00\x00\x00")))
			assert.False(t, trackSelect)
			assert.True(t, trackSave)
			assert.Equal(t, CommandSavepoint, cmd)
		})

		t.Run("Execute は文として数える", func(t *testing.T) {
			t.Parallel()
			cmd, _, track := classifyMessage('E', frontendMessage('E', []byte("\x00\x00\x00\x00\x00")))
			assert.Equal(t, CommandExecute, cmd)
			assert.True(t, track)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("それ以外の種類は記録しない", func(t *testing.T) {
			t.Parallel()
			_, _, track := classifyMessage('S', frontendMessage('S', nil))
			assert.False(t, track)
		})
	})
}

func Test_classifySQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		cases := map[string]Command{
			"begin":                              CommandBegin,
			"BEGIN ISOLATION LEVEL SERIALIZABLE": CommandBegin,
			"start transaction":                  CommandBegin,
			"commit":                             CommandCommit,
			"end":                                CommandCommit,
			"rollback":                           CommandRollback,
			"abort":                              CommandRollback,
			"rollback to savepoint a":            CommandSavepoint,
			"savepoint a":                        CommandSavepoint,
			"release savepoint a":                CommandSavepoint,
		}
		for sql, want := range cases {
			t.Run(sql+" を分類する", func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, want, classifySQL(sql))
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx 制御でない文は Other", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, CommandOther, classifySQL("INSERT INTO outbox DEFAULT VALUES"))
		})
	})
}

func Test_cString(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終端の 0 までを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "abc", cString([]byte("abc\x00def")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終端が無ければ全体を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "abc", cString([]byte("abc")))
		})
	})
}

func Test_nextFrame(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("届いたフレームを返す", func(t *testing.T) {
			t.Parallel()
			frames := make(chan clientFrame, 1)
			frames <- clientFrame{typ: 'Q'}
			got, ok := nextFrame(frames, make(chan struct{}))
			assert.True(t, ok)
			assert.Equal(t, byte('Q'), got.typ)
		})

		t.Run("切断の後も、受け取り済みのフレームは返す", func(t *testing.T) {
			t.Parallel()
			const buffered = 64 // select は用意のできた方を無作為に選ぶため、繰り返して両方を通す
			frames := make(chan clientFrame, buffered)
			for range buffered {
				frames <- clientFrame{typ: 'E'}
			}
			gone := make(chan struct{})
			close(gone)
			received := 0
			for range buffered {
				if got, ok := nextFrame(frames, gone); ok && got.typ == 'E' {
					received++
				}
			}
			assert.Equal(t, buffered, received)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("切断の後にフレームが無ければ false", func(t *testing.T) {
			t.Parallel()
			gone := make(chan struct{})
			close(gone)
			_, ok := nextFrame(make(chan clientFrame), gone)
			assert.False(t, ok)
		})
	})
}

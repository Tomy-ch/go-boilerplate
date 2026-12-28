package pgcount

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/safecast"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	protocolVersion3 = protocolMajor << protocolMajorBits
	sslRequestCode   = 80877103
	waitLimit        = 5 * time.Second
)

func appendLength(t *testing.T, dst []byte, length int) []byte {
	t.Helper()
	size, err := safecast.IntToInt32(length)
	require.NoError(t, err)
	dst, err = binary.Append(dst, binary.BigEndian, size)
	require.NoError(t, err)
	return dst
}

// frontend は、種類が typ で、本文が body のメッセージを作ります。
func frontend(t *testing.T, typ byte, body string) []byte {
	t.Helper()
	return append(appendLength(t, []byte{typ}, lengthSize+len(body)), body...)
}

func startupMessage(t *testing.T, code uint32, rest string) []byte {
	t.Helper()
	return append(binary.BigEndian.AppendUint32(appendLength(t, nil, startupHeaderSize+len(rest)), code), rest...)
}

// openCounted は、counter を通る、接続が 1 本だけの DB を開きます。
func openCounted(t *testing.T, counter *Counter) driver.DatabaseDriver {
	t.Helper()
	return testkit.NewObservedTestDB(t, func(testkit.ObservedQuery) {}, counter.Route, func(l *config.Loader) {
		l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1
	})
}

// unstarted は、upstream へ中継する、待ち受けていない Counter を作ります。
func unstarted(t *testing.T, upstream string) *Counter {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	return &Counter{upstream: upstream, listener: listener}
}

func dial(t *testing.T, c *Counter) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", c.listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func ignore([]byte) error { return nil }

func isSleeping(ctx context.Context, db driver.DatabaseDriver, pid int) (bool, error) {
	var sleeping bool
	err := db.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event = 'PgSleep')", pid).Scan(&sleeping)
	return sleeping, err
}

// startRelay は、ctx で c の中継を始め、クライアントの側の接続を返します。中継は、試験の終わりに止めます。
func startRelay(ctx context.Context, t *testing.T, c *Counter) net.Conn {
	t.Helper()
	near, far := net.Pipe()
	require.NoError(t, far.SetDeadline(time.Now().Add(waitLimit)))
	c.wg.Go(func() { c.relay(ctx, near) })
	t.Cleanup(func() {
		_ = far.Close()
		c.wg.Wait()
	})
	return far
}

func acceptOne(t *testing.T, listener net.Listener) net.Conn {
	t.Helper()
	tcp, ok := listener.(*net.TCPListener)
	require.True(t, ok)
	require.NoError(t, tcp.SetDeadline(time.Now().Add(waitLimit)))
	conn, err := tcp.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(waitLimit)))
	return conn
}

func requirePassed(t *testing.T, from io.Writer, to io.Reader, message []byte) {
	t.Helper()
	_, err := from.Write(message)
	require.NoError(t, err)
	got := make([]byte, len(message))
	_, err = io.ReadFull(to, got)
	require.NoError(t, err)
	require.Equal(t, message, got)
}

func requireClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(waitLimit))
	_, err := conn.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

// bindBody は、形式を formats 個、引数を NULL で params 個持つ Bind の本文を作ります。
func bindBody(portal, statement string, formats, params uint16) string {
	body := binary.BigEndian.AppendUint16([]byte(portal+"\x00"+statement+"\x00"), formats)
	body = append(body, make([]byte, int16Size*int(formats))...)
	body = binary.BigEndian.AppendUint16(body, params)
	return string(append(body, bytes.Repeat([]byte{0xff}, lengthSize*int(params))...))
}

func TestStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("温めた接続の同じ文は、引数の値によらず、1 往復で同じ引数の数になる", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			counter := Start(t)
			db := openCounted(t, counter)
			sum := func(a, b int) {
				var got int
				require.NoError(t, db.QueryRow(ctx, "SELECT $1::int + $2::int", a, b).Scan(&got))
				require.Equal(t, a+b, got)
			}
			sum(1, 2)

			counter.Reset()
			sum(3, 4)
			assert.Equal(t, Counts{RoundTrips: 1, Binds: []int{2}}, counter.Snapshot())
		})

		t.Run("tx の始まりと終わりも往復に数える", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			counter := Start(t)
			db := openCounted(t, counter)

			counter.Reset()
			tx, err := db.Begin(ctx)
			require.NoError(t, err)
			require.NoError(t, tx.Rollback(ctx))
			assert.Equal(t, 2, counter.Snapshot().RoundTrips)
		})

		t.Run("実行中の文の取り消しを、PostgreSQL へ届ける", func(t *testing.T) {
			t.Parallel()
			direct := testkit.NewTestDB(t)
			ctx, cancel := context.WithTimeout(t.Context(), 2*waitLimit)
			defer cancel()
			tx, err := openCounted(t, Start(t)).Begin(ctx)
			require.NoError(t, err)
			defer func() {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), waitLimit)
				defer cancel()
				_ = tx.Rollback(ctx)
			}()
			var pid int
			require.NoError(t, tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
			ended := make(chan struct{})
			var execErr error
			go func() {
				defer close(ended)
				_, execErr = tx.Exec(ctx, "SELECT pg_sleep(60)")
			}()
			defer func() {
				cancel()
				<-ended
			}()
			require.Eventually(t, func() bool {
				sleeping, err := isSleeping(ctx, direct, pid)
				return err == nil && sleeping
			}, waitLimit, 10*time.Millisecond)

			require.NoError(t, tx.Conn().PgConn().CancelRequest(ctx))
			<-ended
			var pgErr *pgconn.PgError
			require.ErrorAs(t, execErr, &pgErr)
			assert.Equal(t, "57014", pgErr.Code)
		})
	})
}

func TestCounter_Route(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先だけを Counter に替える", func(t *testing.T) {
			t.Parallel()
			c := &Counter{host: "127.0.0.1", port: 1234}
			before := config.NewDatabaseConfig(config.MockConfigForTest(t))

			after := config.NewDatabaseConfig(config.MockConfigForTest(t, c.Route))
			assert.Equal(t, "127.0.0.1", after.Host())
			assert.Equal(t, 1234, after.Port())
			assert.Equal(t, before.DBName(), after.DBName())
		})
	})
}

func TestCounter_Reset(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("往復と引数の数を 0 に戻す", func(t *testing.T) {
			t.Parallel()
			c := &Counter{counts: Counts{RoundTrips: 2, Binds: []int{1}}}

			c.Reset()
			assert.Equal(t, Counts{}, c.Snapshot())
		})
	})
}

func TestCounter_Snapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返した値は、その後に数えても、書き換えても、もとの数と影響し合わない", func(t *testing.T) {
			t.Parallel()
			c := &Counter{counts: Counts{RoundTrips: 1, Binds: []int{3}}}

			got := c.Snapshot()
			got.Binds[0] = 9
			require.NoError(t, (&exchange{counter: c}).sent(frontend(t, 'B', bindBody("", "", 0, 4))))
			assert.Equal(t, []int{9}, got.Binds)
			assert.Equal(t, Counts{RoundTrips: 1, Binds: []int{3, 4}}, c.Snapshot())
		})
	})
}

func TestCounter_stop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いたままの接続があっても、すべて閉じて終わる", func(t *testing.T) {
			t.Parallel()
			c := unstarted(t, "127.0.0.1:0")
			c.wg.Go(func() { c.accept(t.Context()) })
			client := dial(t, c)
			require.Eventually(t, func() bool {
				c.mu.Lock()
				defer c.mu.Unlock()
				return len(c.conns) == 1
			}, waitLimit, time.Millisecond)

			c.stop()
			requireClosed(t, client)
		})
	})
}

func TestCounter_accept(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ち受けを閉じると終わる", func(t *testing.T) {
			t.Parallel()
			c := unstarted(t, "127.0.0.1:0")
			require.NoError(t, c.listener.Close())

			c.accept(t.Context())
			assert.Empty(t, c.conns)
		})
	})
}

func TestCounter_track(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("止めた後に渡された接続は、すぐ閉じる", func(t *testing.T) {
			t.Parallel()
			near, far := net.Pipe()
			c := &Counter{closed: true}

			c.track(near)
			requireClosed(t, far)
		})
	})
}

func TestCounter_relay(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両側のメッセージをそのまま渡し、文がエラーでも、区切りの応答が届いた時に 1 往復と数える", func(t *testing.T) {
			t.Parallel()
			upstream := unstarted(t, "").listener
			c := &Counter{upstream: upstream.Addr().String()}
			client := startRelay(t.Context(), t, c)
			startup, ready := startupMessage(t, protocolVersion3, ""), frontend(t, 'Z', "I")
			_, err := client.Write(startup)
			require.NoError(t, err)
			server := acceptOne(t, upstream)
			got := make([]byte, len(startup))
			_, err = io.ReadFull(server, got)
			require.NoError(t, err)
			require.Equal(t, startup, got)

			requirePassed(t, server, client, ready)
			requirePassed(t, client, server, frontend(t, 'P', "\x00SELECT\x00\x00\x00"))
			requirePassed(t, client, server, frontend(t, 'S', ""))
			requirePassed(t, client, server, frontend(t, 'Q', poolPing))
			requirePassed(t, server, client, frontend(t, 'E', "\x00"))
			assert.Zero(t, c.Snapshot().RoundTrips)
			requirePassed(t, server, client, ready)
			assert.Equal(t, 1, c.Snapshot().RoundTrips)
			requirePassed(t, server, client, ready)
			assert.Equal(t, 1, c.Snapshot().RoundTrips)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TLS の依頼には応えず、接続を閉じる", func(t *testing.T) {
			t.Parallel()
			client := startRelay(t.Context(), t, unstarted(t, "127.0.0.1:0"))

			_, err := client.Write(startupMessage(t, sslRequestCode, ""))
			require.NoError(t, err)
			requireClosed(t, client)
		})

		t.Run("PostgreSQL につながらなければ、接続を閉じる", func(t *testing.T) {
			t.Parallel()
			gone := unstarted(t, "")
			require.NoError(t, gone.listener.Close())
			client := startRelay(t.Context(), t, &Counter{upstream: gone.listener.Addr().String()})

			_, err := client.Write(startupMessage(t, protocolVersion3, ""))
			require.NoError(t, err)
			requireClosed(t, client)
		})

		t.Run("止めた後は、PostgreSQL へつながず、接続を閉じる", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			client := startRelay(ctx, t, &Counter{upstream: unstarted(t, "").listener.Addr().String()})

			_, err := client.Write(startupMessage(t, protocolVersion3, ""))
			require.NoError(t, err)
			requireClosed(t, client)
		})

		t.Run("Sync の前の単純な問い合わせは送らず、往復に数えずに接続を閉じる", func(t *testing.T) {
			t.Parallel()
			upstream := unstarted(t, "").listener
			c := &Counter{upstream: upstream.Addr().String()}
			client := startRelay(t.Context(), t, c)
			passed := slices.Concat(startupMessage(t, protocolVersion3, ""), frontend(t, 'P', "\x00SELECT\x00\x00\x00"))

			_, err := client.Write(slices.Concat(passed, frontend(t, 'Q', poolPing)))
			require.NoError(t, err)
			requireClosed(t, client)
			got, err := io.ReadAll(acceptOne(t, upstream))
			require.NoError(t, err)
			assert.Equal(t, passed, got)
			assert.Equal(t, Counts{}, c.Snapshot())
		})

		t.Run("引数の数を読めない Bind は送らず、接続を閉じる", func(t *testing.T) {
			t.Parallel()
			upstream := unstarted(t, "").listener
			client := startRelay(t.Context(), t, &Counter{upstream: upstream.Addr().String()})
			startup := startupMessage(t, protocolVersion3, "")

			_, err := client.Write(slices.Concat(startup, frontend(t, 'B', "")))
			require.NoError(t, err)
			requireClosed(t, client)
			got, err := io.ReadAll(acceptOne(t, upstream))
			require.NoError(t, err)
			assert.Equal(t, startup, got)
		})
	})
}

func Test_exchange_sent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Bind の引数の数を数え、往復は、応答が届くまで数えない", func(t *testing.T) {
			t.Parallel()
			c := &Counter{}
			e := &exchange{counter: c}

			for _, m := range [][]byte{
				frontend(t, 'P', "stmt\x00SELECT $1\x00\x00\x00"),
				frontend(t, 'B', bindBody("", "stmt", 0, 1)),
				frontend(t, 'E', "\x00\x00\x00\x00\x00"),
				frontend(t, 'S', ""),
				frontend(t, 'Q', "SELECT 1\x00"),
			} {
				require.NoError(t, e.sent(m))
			}
			assert.Equal(t, Counts{Binds: []int{1}}, c.Snapshot())
			assert.Equal(t, []bool{true, true}, e.pending)
		})

		t.Run("接続の確認の文は、往復に数えない区切りにする", func(t *testing.T) {
			t.Parallel()
			e := &exchange{counter: &Counter{}}

			require.NoError(t, e.sent(frontend(t, 'Q', "-- ping\x00")))
			assert.Equal(t, []bool{false}, e.pending)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の数を読めない Bind は、数えずにエラーを返す", func(t *testing.T) {
			t.Parallel()
			c := &Counter{}

			require.ErrorIs(t, (&exchange{counter: c}).sent(frontend(t, 'B', "")), io.EOF)
			assert.Equal(t, Counts{}, c.Snapshot())
		})

		t.Run("Sync の前の単純な問い合わせは、断る", func(t *testing.T) {
			t.Parallel()
			e := &exchange{counter: &Counter{}}

			require.NoError(t, e.sent(frontend(t, 'P', "\x00SELECT 1\x00\x00\x00")))
			require.ErrorIs(t, e.sent(frontend(t, 'Q', "SELECT 1\x00")), errUnsyncedQuery)
			assert.Empty(t, e.pending)
		})
	})
}

func Test_exchange_received(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答の終わりが届くたびに、送った順の区切りを 1 つずつ数える", func(t *testing.T) {
			t.Parallel()
			c := &Counter{}
			e := &exchange{counter: c, pending: []bool{false, true}}

			require.NoError(t, e.received(frontend(t, 'C', "SELECT 1\x00")))
			require.NoError(t, e.received(frontend(t, 'Z', "I")))
			assert.Zero(t, c.Snapshot().RoundTrips)
			require.NoError(t, e.received(frontend(t, 'Z', "I")))
			assert.Equal(t, 1, c.Snapshot().RoundTrips)
			assert.Empty(t, e.pending)
		})

		t.Run("接続の始まりの応答は数えない", func(t *testing.T) {
			t.Parallel()
			c := &Counter{}

			require.NoError(t, (&exchange{counter: c}).received(frontend(t, 'Z', "I")))
			assert.Equal(t, Counts{}, c.Snapshot())
		})
	})
}

func Test_forward(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つずつ observe に渡しながら、同じ並びで送る", func(t *testing.T) {
			t.Parallel()
			first, second := frontend(t, 'Q', "SELECT 1\x00"), frontend(t, 'S', "")
			var got bytes.Buffer
			var observed [][]byte

			forward(bytes.NewReader(slices.Concat(first, second)), &got, func(m []byte) error {
				observed = append(observed, m)
				return nil
			})
			assert.Equal(t, slices.Concat(first, second), got.Bytes())
			assert.Equal(t, [][]byte{first, second}, observed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("observe が失敗したメッセージは送らずに終わる", func(t *testing.T) {
			t.Parallel()
			var got bytes.Buffer

			forward(bytes.NewReader(frontend(t, 'S', "")), &got, func([]byte) error { return io.ErrUnexpectedEOF })
			assert.Empty(t, got.Bytes())
		})

		t.Run("送れなければ、続きを読まずに終わる", func(t *testing.T) {
			t.Parallel()
			near, far := net.Pipe()
			require.NoError(t, far.Close())
			next := frontend(t, 'S', "")
			from := bytes.NewReader(slices.Concat(frontend(t, 'S', ""), next))

			forward(from, near, ignore)
			assert.Equal(t, len(next), from.Len())
		})
	})
}

func Test_bindCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポータルと文の名前、形式の並びを飛ばして、引数の数を読む", func(t *testing.T) {
			t.Parallel()
			got, err := bindCount([]byte(bindBody("portal", "stmt", 3, 5)))
			require.NoError(t, err)
			assert.Equal(t, 5, got)
		})

		t.Run("上限の 65,535 個を読む", func(t *testing.T) {
			t.Parallel()
			got, err := bindCount([]byte(bindBody("", "", 0, 65535)))
			require.NoError(t, err)
			assert.Equal(t, 65535, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の終わりが無ければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := bindCount([]byte("portal\x00stmt"))
			require.ErrorIs(t, err, io.EOF)
		})

		t.Run("形式の数が欠けていれば、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := bindCount([]byte("\x00\x00\x00"))
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})

		t.Run("形式の並びが数より短ければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := bindCount([]byte("\x00\x00\x00\x02\x00\x00"))
			require.ErrorIs(t, err, io.EOF)
		})

		t.Run("引数の数が無ければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := bindCount([]byte("\x00\x00\x00\x00"))
			require.ErrorIs(t, err, io.EOF)
		})
	})
}

func Test_readStartup(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続の始まりのメッセージを、そのまま返す", func(t *testing.T) {
			t.Parallel()
			want := startupMessage(t, protocolVersion3, "user\x00test\x00\x00")

			got, err := readStartup(bytes.NewReader(append(bytes.Clone(want), 'Q')))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})

		t.Run("文の取り消しの依頼を、そのまま返す", func(t *testing.T) {
			t.Parallel()
			want := startupMessage(t, cancelRequestCode, "12345678")

			got, err := readStartup(bytes.NewReader(want))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TLS の依頼は断る", func(t *testing.T) {
			t.Parallel()
			_, err := readStartup(bytes.NewReader(startupMessage(t, sslRequestCode, "")))
			require.ErrorIs(t, err, errUnsupportedStartup)
		})

		t.Run("途中で終わればエラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := readStartup(bytes.NewReader([]byte{0, 0}))
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})
	})
}

func Test_readMessage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つ分だけを読む", func(t *testing.T) {
			t.Parallel()
			want := frontend(t, 'Q', "SELECT 1\x00")

			got, err := readMessage(bytes.NewReader(append(bytes.Clone(want), frontend(t, 'S', "")...)))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次のメッセージが無ければ EOF を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readMessage(bytes.NewReader(nil))
			require.ErrorIs(t, err, io.EOF)
		})
	})
}

func Test_readRest(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長さが読んだ部分より短ければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := readRest(bytes.NewReader(nil), make([]byte, messageHeaderSize), messageHeaderSize-1)
			require.ErrorIs(t, err, errInvalidLength)
		})

		t.Run("長さが上限を超えれば、続きを読まずにエラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := readRest(bytes.NewReader(nil), make([]byte, messageHeaderSize), maxMessageSize+1)
			require.ErrorIs(t, err, errInvalidLength)
		})

		t.Run("続きが足りなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := readRest(bytes.NewReader([]byte{1}), make([]byte, messageHeaderSize), messageHeaderSize+2)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})
	})
}

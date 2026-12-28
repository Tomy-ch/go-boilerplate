package pgcount

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/safecast"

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
			db := openCounted(t, Start(t))
			var pid int
			require.NoError(t, db.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&pid))
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()

			_, err := db.Exec(ctx, "SELECT pg_sleep(60)")
			require.ErrorIs(t, err, context.DeadlineExceeded)
			direct := testkit.NewTestDB(t)
			require.Eventually(t, func() bool {
				var sleeping bool
				err := direct.QueryRow(t.Context(),
					"SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event = 'PgSleep')", pid).Scan(&sleeping)
				return err == nil && !sleeping
			}, waitLimit, 10*time.Millisecond)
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
			c.count(frontend(t, 'S', ""))
			assert.Equal(t, 1, got.RoundTrips)
			assert.Equal(t, Counts{RoundTrips: 2, Binds: []int{3}}, c.Snapshot())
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
			c.wg.Go(c.accept)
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

			c.accept()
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

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TLS の依頼には応えず、接続を閉じる", func(t *testing.T) {
			t.Parallel()
			c := unstarted(t, "127.0.0.1:0")
			near, far := net.Pipe()
			c.wg.Go(func() { c.relay(near) })

			_, err := far.Write(startupMessage(t, sslRequestCode, ""))
			require.NoError(t, err)
			requireClosed(t, far)
			c.wg.Wait()
		})

		t.Run("PostgreSQL につながらなければ、接続を閉じる", func(t *testing.T) {
			t.Parallel()
			gone := unstarted(t, "")
			require.NoError(t, gone.listener.Close())
			c := &Counter{upstream: gone.listener.Addr().String()}
			near, far := net.Pipe()
			c.wg.Go(func() { c.relay(near) })

			_, err := far.Write(startupMessage(t, protocolVersion3, ""))
			require.NoError(t, err)
			requireClosed(t, far)
			c.wg.Wait()
		})
	})
}

func TestCounter_forward(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数えながら、同じ並びで送る", func(t *testing.T) {
			t.Parallel()
			sent := append(frontend(t, 'Q', "SELECT 1\x00"), frontend(t, 'S', "")...)
			c := &Counter{}
			var got bytes.Buffer

			c.forward(bytes.NewReader(sent), &got)
			assert.Equal(t, sent, got.Bytes())
			assert.Equal(t, 2, c.Snapshot().RoundTrips)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送れなければ、続きを読まずに終わる", func(t *testing.T) {
			t.Parallel()
			near, far := net.Pipe()
			require.NoError(t, far.Close())
			c := &Counter{}

			c.forward(bytes.NewReader(append(frontend(t, 'S', ""), frontend(t, 'S', "")...)), near)
			assert.Equal(t, 1, c.Snapshot().RoundTrips)
		})
	})
}

func TestCounter_count(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Sync と単純な問い合わせを往復に、Bind を引数の数に数える", func(t *testing.T) {
			t.Parallel()
			c := &Counter{}

			c.count(frontend(t, 'P', "stmt\x00SELECT $1\x00\x00\x00"))
			c.count(frontend(t, 'B', bindBody("", "stmt", 0, 1)))
			c.count(frontend(t, 'E', "\x00\x00\x00\x00\x00"))
			c.count(frontend(t, 'S', ""))
			c.count(frontend(t, 'Q', "SELECT 1\x00"))
			assert.Equal(t, Counts{RoundTrips: 2, Binds: []int{1}}, c.Snapshot())
		})

		t.Run("接続の確認の文は数えない", func(t *testing.T) {
			t.Parallel()
			c := &Counter{}

			c.count(frontend(t, 'Q', "-- ping\x00"))
			assert.Equal(t, Counts{}, c.Snapshot())
		})
	})
}

func Test_bindCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポータルと文の名前、形式の並びを飛ばして、引数の数を読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, 5, bindCount([]byte(bindBody("portal", "stmt", 3, 5))))
		})

		t.Run("上限の 65,535 個を読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, 65535, bindCount([]byte(bindBody("", "", 0, 65535))))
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

		t.Run("続きが足りなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := readRest(bytes.NewReader([]byte{1}), make([]byte, messageHeaderSize), messageHeaderSize+2)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})
	})
}

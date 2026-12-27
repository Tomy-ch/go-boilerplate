package httpclient

import (
	"context"
	"net/http"
	"syscall"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsDestinationBlocked(t *testing.T) {
	t.Parallel()

	allow := ContextWithAllowPrivateNetwork(context.Background(), true)
	deny := ContextWithAllowPrivateNetwork(context.Background(), false)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先の検査が拒否したエラーは、理由によらず true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, IsDestinationBlocked(guardedDialControl(allow, "tcp", "noport", nil)))
			assert.True(t, IsDestinationBlocked(guardedDialControl(allow, "tcp", "example.com:80", nil)))
			assert.True(t, IsDestinationBlocked(guardedDialControl(allow, "tcp", "169.254.169.254:80", nil)))
			assert.True(t, IsDestinationBlocked(guardedDialControl(allow, "tcp", "240.0.0.1:80", nil)))
			assert.True(t, IsDestinationBlocked(guardedDialControl(deny, "tcp", "127.0.0.1:80", nil)))
		})

		t.Run("http.Client が包んで返したエラーでも true を返す", func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(deny, http.MethodGet, "http://127.0.0.1:1", nil)
			require.NoError(t, err)

			_, err = (&http.Client{Transport: NewGuardedHTTPClientTransport(t).RoundTripper()}).Do(req)

			require.Error(t, err)
			assert.True(t, IsDestinationBlocked(err))
		})

		t.Run("検査を通った接続とほかのエラーは false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, IsDestinationBlocked(guardedDialControl(allow, "tcp", "127.0.0.1:80", nil)))
			assert.False(t, IsDestinationBlocked(xerrors.New("connection refused")))
		})
	})
}

func Test_blockedDestinationError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拒否の理由の文をそのまま返す", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.Wrap(errSSRFPrivateAddress, "127.0.0.1")

			assert.Equal(t, cause.Error(), (&blockedDestinationError{cause: cause}).Error())
		})
	})
}

func Test_blockedDestinationError_Unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("拒否の理由のエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&blockedDestinationError{cause: errSSRFPrivateAddress}).Unwrap(), errSSRFPrivateAddress)
		})
	})
}

func Test_blockedDestinationError_RetryableError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再試行しない印として false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, (&blockedDestinationError{cause: errSSRFPrivateAddress}).RetryableError())
		})
	})
}

func TestContextWithAllowPrivateNetwork(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("trueを設定するとSSRFガードがloopback宛てを許可する", func(t *testing.T) {
			t.Parallel()

			ctx := ContextWithAllowPrivateNetwork(context.Background(), true)

			require.NoError(t, guardedDialControl(ctx, "tcp", "127.0.0.1:8080", nil))
		})

		t.Run("falseを設定するとSSRFガードがloopback宛てを拒否する", func(t *testing.T) {
			t.Parallel()

			ctx := ContextWithAllowPrivateNetwork(context.Background(), false)

			require.ErrorIs(t, guardedDialControl(ctx, "tcp", "127.0.0.1:8080", nil), errSSRFPrivateAddress)
		})

		t.Run("元のctxは変更されず未設定のまま残る", func(t *testing.T) {
			t.Parallel()

			base := context.Background()
			_ = ContextWithAllowPrivateNetwork(base, true)

			assert.False(t, allowPrivateNetworkFromContext(base))
		})
	})
}

func Test_allowPrivateNetworkFromContext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可フラグにtrueが設定されていればtrueを返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, allowPrivateNetworkFromContext(ContextWithAllowPrivateNetwork(context.Background(), true)))
		})

		t.Run("許可フラグにfalseが設定されていればfalseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, allowPrivateNetworkFromContext(ContextWithAllowPrivateNetwork(context.Background(), false)))
		})

		t.Run("許可フラグが未設定なら安全側のfalseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, allowPrivateNetworkFromContext(context.Background()))
		})

		t.Run("許可フラグがbool以外の型なら安全側のfalseを返す", func(t *testing.T) {
			t.Parallel()

			// 同じキーへ別の型が入っても許可へ倒れない（型アサート失敗時の fail-close）。
			ctx := context.WithValue(context.Background(), allowPrivateNetworkKey{}, "true")

			assert.False(t, allowPrivateNetworkFromContext(ctx))
		})
	})
}

func Test_guardedDialControl(t *testing.T) {
	t.Parallel()

	allow := ContextWithAllowPrivateNetwork(context.Background(), true)
	deny := ContextWithAllowPrivateNetwork(context.Background(), false)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("グローバルアドレスは許可する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, guardedDialControl(deny, "tcp", "93.184.216.34:443", nil))
		})

		t.Run("private許可フラグありならloopback/privateを許可する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, guardedDialControl(allow, "tcp", "127.0.0.1:8080", nil))
			require.NoError(t, guardedDialControl(allow, "tcp", "10.0.0.5:80", nil))
			require.NoError(t, guardedDialControl(allow, "tcp", "192.168.1.10:80", nil))
			// CGNAT(RFC 6598) も private 扱いで、フラグありなら許可する。
			require.NoError(t, guardedDialControl(allow, "tcp", "100.64.0.1:80", nil))
		})

		t.Run("CGNAT帯の外(100.128.x)は許可する", func(t *testing.T) {
			t.Parallel()
			// 100.128.0.0 は /10 の外＝グローバル扱いで通ること（過剰ブロック防止）。
			require.NoError(t, guardedDialControl(deny, "tcp", "100.128.0.1:80", nil))
		})

		t.Run("NAT64 Well-Known Prefixに埋め込んだpublic IPv4は許可する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, guardedDialControl(deny, "tcp", "[64:ff9b::5db8:d822]:80", nil)) // 93.184.216.34
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポート無しアドレスはSplitHostPortエラーを返す", func(t *testing.T) {
			t.Parallel()
			// net.SplitHostPort が失敗するアドレス（ポート区切り無し）はそのままエラーを返す。
			require.Error(t, guardedDialControl(deny, "tcp", "noport", nil))
		})

		t.Run("IPリテラルでないホスト名はfail-closeで拒否する", func(t *testing.T) {
			t.Parallel()
			// パース不能なアドレスは許可せず拒否する（fail-close）。
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "example.com:80", nil), errSSRFUnparsableAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "example.com:80", nil), errSSRFUnparsableAddress)
		})

		t.Run("zone付きIPv6リンクローカルはフラグに関わらず拒否する", func(t *testing.T) {
			t.Parallel()
			// fe80::1%eth0 は zone 付きでも link-local と判定してブロックする（判定回避の穴を塞ぐ）。
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "[fe80::1%eth0]:80", nil), errSSRFBlockedAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "[fe80::1%eth0]:80", nil), errSSRFBlockedAddress)
		})

		t.Run("IPv4-mappedのIPv6リテラルでも予約帯/CGNATを拒否する", func(t *testing.T) {
			t.Parallel()
			// netip.Prefix.Contains は family 不一致（IPv4 prefix vs 4-in-6）で false を返すため、
			// Unmap による正規化が退行すると ::ffff: 形式で判定を迂回できてしまう。
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "[::ffff:240.0.0.1]:80", nil), errSSRFReservedAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "[::ffff:100.64.0.1]:80", nil), errSSRFPrivateAddress)
		})

		t.Run("リンクローカル(メタデータ)はフラグに関わらず拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "169.254.169.254:80", nil), errSSRFBlockedAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "169.254.169.254:80", nil), errSSRFBlockedAddress)
		})

		t.Run("リンクローカルのマルチキャストはフラグに関わらず拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "224.0.0.251:80", nil), errSSRFBlockedAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "224.0.0.251:80", nil), errSSRFBlockedAddress)
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "[ff02::1]:80", nil), errSSRFBlockedAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "[ff02::1]:80", nil), errSSRFBlockedAddress)
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "[ff12::1]:80", nil), errSSRFBlockedAddress)
		})

		t.Run("NAT64 Well-Known Prefixに埋め込んだ内部宛てIPは埋め込みIPv4で判定して拒否する", func(t *testing.T) {
			t.Parallel()
			// 埋め込み IPv4 を剥がす正規化が退行すると IPv4 ガードを迂回できる。
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "[64:ff9b::7f00:1]:80", nil), errSSRFPrivateAddress)     // 127.0.0.1
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "[64:ff9b::a00:5]:80", nil), errSSRFPrivateAddress)      // 10.0.0.5
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "[64:ff9b::a9fe:a9fe]:80", nil), errSSRFBlockedAddress) // 169.254.169.254
		})

		t.Run("private許可フラグなしならloopback/privateを拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "127.0.0.1:8080", nil), errSSRFPrivateAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "10.0.0.5:80", nil), errSSRFPrivateAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "192.168.1.10:80", nil), errSSRFPrivateAddress)
		})

		t.Run("private許可フラグなしならCGNAT(100.64.0.0/10)も拒否する", func(t *testing.T) {
			t.Parallel()
			// 境界値も検証する。
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "100.64.0.1:80", nil), errSSRFPrivateAddress)
			require.ErrorIs(t, guardedDialControl(deny, "tcp", "100.127.255.254:80", nil), errSSRFPrivateAddress)
		})

		t.Run("予約/将来利用帯はprivate許可フラグありでも拒否する", func(t *testing.T) {
			t.Parallel()
			// RFC 5737 TEST-NET-1（192.0.2.0/24）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "192.0.2.1:80", nil), errSSRFReservedAddress)
			// RFC 5737 TEST-NET-2（198.51.100.0/24）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "198.51.100.5:80", nil), errSSRFReservedAddress)
			// RFC 5737 TEST-NET-3（203.0.113.0/24）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "203.0.113.5:80", nil), errSSRFReservedAddress)
			// RFC 1112/6890 将来予約（240.0.0.0/4）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "240.0.0.1:80", nil), errSSRFReservedAddress)
			// RFC 2544 ベンチマーク測定用（198.18.0.0/15）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "198.18.0.1:80", nil), errSSRFReservedAddress)
			// RFC 1122/6890「このネットワーク」（0.0.0.0/8）— 0.0.0.0 ちょうど以外も拒否する。
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "0.0.0.1:80", nil), errSSRFReservedAddress)
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "0.1.2.3:80", nil), errSSRFReservedAddress)
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "0.0.0.0:80", nil), errSSRFBlockedAddress)
			// RFC 6890 IETF プロトコル割当（192.0.0.0/24）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "192.0.0.1:80", nil), errSSRFReservedAddress)
			// RFC 3849 IPv6 ドキュメント用（2001:db8::/32）
			require.ErrorIs(t, guardedDialControl(allow, "tcp", "[2001:db8::1]:443", nil), errSSRFReservedAddress)
		})
	})
}

//nolint:paralleltest // 子テストが t.Setenv を使うため関数全体を並列化不可
func Test_newGuardedBaseTransport(t *testing.T) {
	//nolint:paralleltest // 子テストが t.Setenv を使うため並列化不可
	t.Run("正常系", func(t *testing.T) {
		//nolint:paralleltest // 兄弟テストが t.Setenv を使うため並列化不可
		t.Run("指定した dial control を DialContext に持つ transport を返す", func(t *testing.T) {
			tr := newGuardedBaseTransport(permissiveDialControl)

			require.NotNil(t, tr)
			assert.NotNil(t, tr.DialContext)
		})

		//nolint:paralleltest // 兄弟テストが t.Setenv を使うため並列化不可
		t.Run("env 由来 proxy を継承せず Proxy を無効化する", func(t *testing.T) {
			tr := newGuardedBaseTransport(permissiveDialControl)

			assert.Nil(t, tr.Proxy)
		})

		t.Run("proxy 設定下でも dial 先が宛先IPでガードが効く", func(t *testing.T) {
			t.Setenv("HTTP_PROXY", "http://10.0.0.1:3128")
			t.Setenv("HTTPS_PROXY", "http://10.0.0.1:3128")

			var gotAddr string
			control := func(_ context.Context, _, address string, _ syscall.RawConn) error {
				gotAddr = address
				return errTestRoundTrip // 実接続はせず dial 直前で止める
			}

			base := newGuardedBaseTransport(control)
			// 回帰の実効ロックはこれ: Proxy=nil であれば http.Client は ProxyFromEnvironment を参照せず、
			// dial 先が常に宛先になり宛先 IP ガードが効く。SSRF ガード無効化の退行はここで確実に落ちる。
			require.Nil(t, base.Proxy)

			client := &http.Client{Transport: base}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://93.184.216.34:80/x", nil)
			require.NoError(t, err)

			_, err = client.Do(req)
			require.ErrorIs(t, err, errTestRoundTrip)

			// e2e アサート: dial 先が proxy(10.0.0.1) ではなく宛先(93.184.216.34) であること。ただし net/http の
			// proxy 判定は httpproxy 環境変数を一度だけキャッシュするため、他テストの環境変数読取り順序に依存しうる。
			// 実効ロックは上の require.Nil(base.Proxy) 側にあり、本アサートは補助的な end-to-end 確認にとどめる。
			assert.Equal(t, "93.184.216.34:80", gotAddr)
		})
	})
}

package s3_test

import (
	"context"
	"io"
	"net/http"          //nolint:depguard // 送出されたリクエストヘッダを記録するテスト専用のラッパに必要（本番 infra は http を直接使わない）
	"net/http/httptest" //nolint:depguard // gofakes3 の in-process S3 サーバ起動にテスト専用の httptest が必要（本番 infra は http を直接使わない）
	"net/textproto"     //nolint:depguard // ヘッダ名の正規化にテスト専用で必要（本番 infra は http を直接使わない）
	"sync"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	awskit "go-boilerplate/internal/infrastructure/awsclient/testkit"
	s3adapter "go-boilerplate/internal/infrastructure/objectstorage/s3"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	boundary "go-boilerplate/internal/usecase/boundary/objectstorage"
	"go-boilerplate/pkg/xerrors"
)

const (
	testBucket      = "test-bucket"
	nextPageElement = "<NextContinuationToken>tokenmark</NextContinuationToken>"
	datedObject     = "<Contents><Key>products/keymark.png</Key><LastModified>2026-01-02T03:04:05Z</LastModified></Contents>"
)

// requestHeaders は、fake S3 が受け取った最後のリクエストヘッダを保持します。
// gofakes3 は Cache-Control をオブジェクトの metadata へ保存しない（保存対象は X-Amz-* /
// Content-Type / Content-Disposition / Content-Encoding のみ）ため、送出ヘッダ側で検証します。
type requestHeaders struct {
	mu sync.Mutex
	h  http.Header
}

// set は、受け取ったヘッダのスナップショットを記録します。
// 後続のリクエストで元のヘッダが再利用されても記録が変質しないよう複製します。
func (r *requestHeaders) set(h http.Header) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.h = h.Clone()
}

// get は、記録したヘッダから name の値を返します。未設定なら空文字を返します。
func (r *requestHeaders) get(name string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.h.Get(name)
}

// has は、name のヘッダが送出されたかを返します。
// get は「送出されていない」と「空値で送出された」をどちらも空文字として返すため、
// 送出そのものの有無を問う場合はこちらを使います。
func (r *requestHeaders) has(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.h[textproto.CanonicalMIMEHeaderKey(name)]
	return ok
}

// newFakeS3 は、gofakes3 の in-process S3 サーバを起動し、testBucket を作成して
// サーバ・バックエンド（保存内容の検証用）・受信ヘッダの記録を返します。
func newFakeS3(t *testing.T) (*httptest.Server, gofakes3.Backend, *requestHeaders) {
	t.Helper()

	be := s3mem.New()
	received := &requestHeaders{}
	fake := gofakes3.New(be).Server()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.set(r.Header)
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	require.NoError(t, be.CreateBucket(testBucket))
	return ts, be, received
}

// newStorage は、指定エンドポイント・バケットの fake S3 に接続した boundary.Storage を生成します。
func newStorage(t *testing.T, endpoint, bucket string) boundary.Storage {
	t.Helper()

	return newStorageWithOutbound(t, endpoint, bucket, otelhttpclient.NewDisabledOutboundHTTPClient(true))
}

// newStorageWithOutbound は、SSRF ガードの方針を指定して S3 実装を組み立てます。
func newStorageWithOutbound(
	t *testing.T, endpoint, bucket string, outbound *otelhttpclient.OutboundHTTPClient,
) boundary.Storage {
	t.Helper()

	got, err := s3adapter.New(t.Context(), s3adapter.Config{
		Endpoint:        endpoint,
		Region:          "us-east-1",
		Bucket:          bucket,
		AccessKeyID:     "test",
		SecretAccessKey: "test",
		UsePathStyle:    true,
		HTTPClient:      outbound,
	}, observability.NewNoopTracerFactory(t))
	require.NoError(t, err)
	return got
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Config_TracerFactory から Storage を生成する", func(t *testing.T) {
			t.Parallel()

			s := newStorage(t, "http://s3.example.com", testBucket)

			assert.NotNil(t, s)
		})

		t.Run("渡した HTTPClient を SDK が実際に使う", func(t *testing.T) {
			t.Parallel()
			// fake は loopback（private）で待つため、private 網を許可した client でのみ到達できる。
			// ガード付き client が SDK へ届いていなければ、拒否側でも素通りして成功してしまう。
			ts, _, _ := newFakeS3(t)

			allowed := newStorageWithOutbound(
				t, ts.URL, testBucket, otelhttpclient.NewDisabledOutboundHTTPClient(true),
			)
			_, allowedErr := allowed.Put(context.Background(), boundary.PutObject{
				Key: "guard-allowed.txt", Body: []byte("x"), ContentType: "text/plain",
			})

			denied := newStorageWithOutbound(
				t, ts.URL, testBucket, otelhttpclient.NewDisabledOutboundHTTPClient(false),
			)
			_, deniedErr := denied.Put(context.Background(), boundary.PutObject{
				Key: "guard-denied.txt", Body: []byte("x"), ContentType: "text/plain",
			})

			require.NoError(t, allowedErr)
			require.Error(t, deniedErr, "private 網を拒否する client でも到達できており、SDK がガードを使っていない")
		})
	})
}

func Test_storage_Put(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オブジェクトを保存し保存したキーを Path として返す", func(t *testing.T) {
			t.Parallel()

			ts, be, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			body := []byte("\x89PNG\r\n\x1a\n fake image bytes")

			path, err := s.Put(context.Background(), boundary.PutObject{
				Key:         "products/abc123.png",
				Body:        body,
				ContentType: "image/png",
			})

			require.NoError(t, err)
			assert.Equal(t, boundary.Path("products/abc123.png"), path)

			obj, gerr := be.GetObject(testBucket, "products/abc123.png", nil)
			require.NoError(t, gerr)
			defer func() { _ = obj.Contents.Close() }()
			assert.Equal(t, body, readAll(t, obj.Contents))
			assert.Equal(t, "image/png", obj.Metadata["Content-Type"])
		})

		t.Run("CacheControl を指定すると Cache-Control ヘッダを送出する", func(t *testing.T) {
			t.Parallel()

			ts, _, received := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)

			_, err := s.Put(context.Background(), boundary.PutObject{
				Key:          "products/cache.png",
				Body:         []byte("data"),
				ContentType:  "image/png",
				CacheControl: "public, max-age=31536000, immutable",
			})

			require.NoError(t, err)
			assert.Equal(t, "public, max-age=31536000, immutable", received.get("Cache-Control"))
		})

		t.Run("CacheControl が空なら Cache-Control ヘッダを送出しない", func(t *testing.T) {
			t.Parallel()

			ts, _, received := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)

			_, err := s.Put(context.Background(), boundary.PutObject{
				Key:         "products/nocache.png",
				Body:        []byte("data"),
				ContentType: "image/png",
			})

			require.NoError(t, err)
			assert.False(t, received.has("Cache-Control"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないバケットへの保存は ErrUnavailable へ正規化する", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, "missing-bucket")

			_, err := s.Put(context.Background(), boundary.PutObject{
				Key:         "products/x.png",
				Body:        []byte("data"),
				ContentType: "image/png",
			})

			require.Error(t, err)
			assert.True(t, xerrors.Is(err, apperror.ErrUnavailable))
		})
	})
}

func Test_storage_List(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞に一致するオブジェクトをキーと更新時刻で返す", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "products/a.png", "products/b.png", "invoices/c.pdf")

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})

			require.NoError(t, err)
			assert.Equal(t, []string{"products/a.png", "products/b.png"}, listedKeys(got))
			for _, o := range got.Objects {
				assert.False(t, o.ModifiedAt.IsZero())
			}
		})

		t.Run("接頭辞が一致しないオブジェクトは返さない", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "invoices/c.pdf")

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})

			require.NoError(t, err)
			assert.Empty(t, got.Objects)
		})

		t.Run("Limit を超える場合は次カーソルを返し続きを取得できる", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "products/a.png", "products/b.png", "products/c.png")

			first, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/", Limit: 2})
			require.NoError(t, err)
			require.NotEmpty(t, first.NextCursor)
			assert.Len(t, first.Objects, 2)

			second, err := s.List(context.Background(),
				boundary.ListQuery{Prefix: "products/", Cursor: first.NextCursor, Limit: 2})
			require.NoError(t, err)

			assert.Empty(t, second.NextCursor)
			assert.Equal(t, []string{"products/a.png", "products/b.png", "products/c.png"},
				append(listedKeys(first), listedKeys(second)...))
		})

		t.Run("最終ページでは次カーソルを空で返す", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "products/a.png")

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/", Limit: 10})

			require.NoError(t, err)
			assert.Empty(t, got.NextCursor)
		})

		t.Run("続きなしの応答に付いた続きの位置は無視し、最終ページとして返す", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<IsTruncated>false</IsTruncated>"+nextPageElement+datedObject)

			require.NoError(t, err)
			assert.Equal(t, []string{"products/keymark.png"}, listedKeys(got))
			assert.Empty(t, got.NextCursor)
		})

		t.Run("続きの有無も位置も無い応答は、最終ページとして返す", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, datedObject)

			require.NoError(t, err)
			assert.Equal(t, []string{"products/keymark.png"}, listedKeys(got))
			assert.Empty(t, got.NextCursor)
		})

		t.Run("対象が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})

			require.NoError(t, err)
			assert.Empty(t, got.Objects)
			assert.Empty(t, got.NextCursor)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新時刻の無いオブジェクトが混じれば、ページごと失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<IsTruncated>true</IsTruncated>"+nextPageElement+datedObject+
				"<Contents><Key>products/keymark-2.png</Key></Contents>")

			assertListRejected(t, got, err)
		})

		t.Run("更新時刻がゼロ値のオブジェクトが混じれば、ページごと失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<IsTruncated>false</IsTruncated>"+datedObject+
				"<Contents><Key>products/keymark-2.png</Key><LastModified>0001-01-01T00:00:00Z</LastModified></Contents>")

			assertListRejected(t, got, err)
		})

		t.Run("続きがあるのに位置が無ければ失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<IsTruncated>true</IsTruncated>"+datedObject)

			assertListRejected(t, got, err)
		})

		t.Run("続きがあるのに位置が空なら失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<IsTruncated>true</IsTruncated><NextContinuationToken></NextContinuationToken>"+datedObject)

			assertListRejected(t, got, err)
		})

		t.Run("続きの有無が無いのに位置があれば失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, nextPageElement+datedObject)

			assertListRejected(t, got, err)
		})

		t.Run("続きの有無が無いのに空の位置があれば失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<NextContinuationToken></NextContinuationToken>"+datedObject)

			assertListRejected(t, got, err)
		})

		t.Run("続きの有無が空なら失敗にする", func(t *testing.T) {
			t.Parallel()

			got, err := listFrom(t, "<IsTruncated></IsTruncated>"+datedObject)

			assertListRejected(t, got, err)
		})

		t.Run("接続に失敗しても、接頭辞とカーソルをエラーの文に残さない", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorageWithOutbound(t, ts.URL, testBucket, otelhttpclient.NewDisabledOutboundHTTPClient(false))

			_, err := s.List(context.Background(), boundary.ListQuery{Prefix: "prefixmark", Cursor: "cursormark"})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Contains(t, err.Error(), "S3 ListObjectsV2: request sending")
			assert.NotContains(t, err.Error(), ts.URL)
			assert.NotContains(t, err.Error(), "prefixmark")
			assert.NotContains(t, err.Error(), "cursormark")
			assert.NotContains(t, err.Error(), "continuation-token")
		})

		t.Run("存在しないバケットの列挙は ErrUnavailable へ正規化する", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, "missing-bucket")

			_, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})

			require.Error(t, err)
			assert.True(t, xerrors.Is(err, apperror.ErrUnavailable))
		})
	})
}

func TestErrorTextContract(t *testing.T) {
	t.Parallel()

	awskit.CheckErrorText(t, awskit.RESTErrorBody, func(t *testing.T, endpoint string) error {
		t.Helper()
		_, err := newStorage(t, endpoint, testBucket).List(t.Context(), boundary.ListQuery{})
		return err
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保存と削除も、サービスが返した説明の文を残さない", func(t *testing.T) {
			t.Parallel()

			s := newStorage(t, awskit.NewServer(t, awskit.ErrorResponse(awskit.RESTErrorBody)).URL, testBucket)

			_, putErr := s.Put(t.Context(), boundary.PutObject{Key: "a.txt", Body: []byte("x"), ContentType: "text/plain"})
			deleteErr := s.Delete(t.Context(), []string{"a.txt"})

			require.ErrorIs(t, putErr, apperror.ErrUnavailable)
			assert.Contains(t, putErr.Error(), "S3 PutObject: http status 403, code AccessDenied, request id request-1")
			assert.NotContains(t, putErr.Error(), awskit.Mark)
			require.ErrorIs(t, deleteErr, apperror.ErrUnavailable)
			assert.Contains(t, deleteErr.Error(), "S3 DeleteObjects: http status 403, code AccessDenied, request id request-1")
			assert.NotContains(t, deleteErr.Error(), awskit.Mark)
		})
	})
}

func Test_storage_Delete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定したキーのオブジェクトだけを削除する", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "products/gone.png", "products/kept.png")

			require.NoError(t, s.Delete(context.Background(), []string{"products/gone.png"}))

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})
			require.NoError(t, err)
			assert.Equal(t, []string{"products/kept.png"}, listedKeys(got))
		})

		t.Run("存在しないキーの削除は成功として扱い再実行しても結果が変わらない", func(t *testing.T) {
			t.Parallel()

			// 冪等性はこのジョブの再実行安全性そのもの。存在しないキーで失敗すると、
			// 一度回収された孤児が次回以降ジョブ全体を落とすようになる。
			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "products/a.png")

			require.NoError(t, s.Delete(context.Background(), []string{"products/a.png"}))
			require.NoError(t, s.Delete(context.Background(), []string{"products/a.png"}))

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})
			require.NoError(t, err)
			assert.Empty(t, got.Objects)
		})

		t.Run("キーが空なら何もせず成功する", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, testBucket)
			putObjects(t, s, "products/a.png")

			require.NoError(t, s.Delete(context.Background(), nil))

			got, err := s.List(context.Background(), boundary.ListQuery{Prefix: "products/"})
			require.NoError(t, err)
			assert.Equal(t, []string{"products/a.png"}, listedKeys(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないバケットへの削除は ErrUnavailable へ正規化する", func(t *testing.T) {
			t.Parallel()

			ts, _, _ := newFakeS3(t)
			s := newStorage(t, ts.URL, "missing-bucket")

			err := s.Delete(context.Background(), []string{"products/a.png"})

			require.Error(t, err)
			assert.True(t, xerrors.Is(err, apperror.ErrUnavailable))
		})

		t.Run("一部のキーだけ削除に失敗した応答は ErrUnavailable として扱う", func(t *testing.T) {
			t.Parallel()

			// S3 はキー単位の失敗を呼び出しエラーではなく応答本文で返す。これを成功として扱うと、
			// 消えていないオブジェクトを消えたものとして数え、回収ジョブが以後その孤児を報告しなくなる。
			ts := newPartialDeleteFailureS3(t, "AccessDenied")
			s := newStorage(t, ts.URL, testBucket)

			err := s.Delete(context.Background(), []string{"products/ok.png", "products/ng.png"})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Contains(t, err.Error(), "failed for 1 keys: code AccessDenied")
			assert.NotContains(t, err.Error(), awskit.Mark)
		})

		t.Run("キー単位の失敗のコードが形に合わなければ、invalid にする", func(t *testing.T) {
			t.Parallel()

			s := newStorage(t, newPartialDeleteFailureS3(t, awskit.Mark+" text").URL, testBucket)

			err := s.Delete(context.Background(), []string{"products/ng.png"})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Contains(t, err.Error(), "failed for 1 keys: code invalid")
			assert.NotContains(t, err.Error(), awskit.Mark)
		})
	})
}

// newPartialDeleteFailureS3 は、DeleteObjects に対してキー単位の失敗を含む応答を返す
// テスト専用の S3 サーバを起動します。gofakes3 のインメモリ実装は部分失敗を作れないため、
// 応答本文を直接組み立てます。
func newPartialDeleteFailureS3(t *testing.T, code string) *httptest.Server {
	t.Helper()

	body := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">` +
		`<Error><Key>products/ng.png</Key><Code>` + code + `</Code><Message>` + awskit.Mark + `</Message></Error>` +
		`</DeleteResult>`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// putObjects は、指定キーのオブジェクトを保存するテストヘルパーです。
func putObjects(t *testing.T, s boundary.Storage, keys ...string) {
	t.Helper()

	for _, k := range keys {
		_, err := s.Put(context.Background(), boundary.PutObject{
			Key:         k,
			Body:        []byte("data"),
			ContentType: "application/octet-stream",
		})
		require.NoError(t, err)
	}
}

// listedKeys は、列挙結果からキーだけを取り出すテストヘルパーです。
func listedKeys(r boundary.ListResult) []string {
	keys := make([]string, 0, len(r.Objects))
	for _, o := range r.Objects {
		keys = append(keys, o.Key)
	}
	return keys
}

// listFrom は、ListObjectsV2 の結果の中身が elements である応答を返すサーバーに対して列挙します。
func listFrom(t *testing.T, elements string) (boundary.ListResult, error) {
	t.Helper()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<ListBucketResult>"+elements+"</ListBucketResult>")
	}))
	t.Cleanup(ts.Close)

	return newStorage(t, ts.URL, testBucket).List(t.Context(), boundary.ListQuery{Prefix: "products/"})
}

// assertListRejected は、列挙が結果を返さずに失敗し、エラーの文に応答のキーと位置が残らないことを確かめます。
func assertListRejected(t *testing.T, got boundary.ListResult, err error) {
	t.Helper()

	require.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.Equal(t, boundary.ListResult{}, got)
	assert.NotContains(t, err.Error(), "keymark")
	assert.NotContains(t, err.Error(), "tokenmark")
}

// readAll は、io.Reader を最後まで読み切って返すテストヘルパーです。
func readAll(t *testing.T, r io.Reader) []byte {
	t.Helper()

	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return b
}

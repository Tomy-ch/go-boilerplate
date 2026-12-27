// Package testkit は、AWS SDK を使う adapter が、相手の送った文をエラーに残さないことを確かめる補助を提供します。
package testkit

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// Mark は、相手が送った文の印です。外へ出すエラーの文にあってはなりません。
	Mark = "responsemark"

	// JSONErrorBody は、SQS と DynamoDB のエラーの本文です。
	JSONErrorBody = `{"__type":"AccessDenied","message":"` + Mark + `"}`
	// QueryErrorBody は、SNS のエラーの本文です。
	QueryErrorBody = `<ErrorResponse><Error><Code>AccessDenied</Code><Message>` + Mark +
		`</Message></Error><RequestId>request-1</RequestId></ErrorResponse>`
	// RESTErrorBody は、S3 のエラーの本文です。
	RESTErrorBody = `<Error><Code>AccessDenied</Code><Message>` + Mark + `</Message><RequestId>request-1</RequestId></Error>`

	// MalformedResponse は、HTTP として読めない応答です。送信のエラーの文に Mark が入ります。
	MalformedResponse = Mark + headerEnd
	// TruncatedResponse は、本文が途中で切れる応答です。
	TruncatedResponse = "HTTP/1.1 200 OK\r\nContent-Length: 4096\r\nConnection: close" + headerEnd + "<" + Mark
	// MalformedTrailer は、本文の終わりが読めない応答です。読み取りのエラーの文に Mark が入ります。
	MalformedTrailer = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close" + headerEnd + "0\r\n" + Mark + headerEnd

	headerEnd       = "\r\n\r\n"
	connectionLimit = 10 * time.Second
)

// Server は、どの要求にも同じ応答を返して接続を切る loopback のサーバーです。
type Server struct {
	URL string

	requests atomic.Int32
}

// NewServer は、response をそのまま返す Server を起動します。空なら、応答せずに接続を切ります。
func NewServer(t *testing.T, response string) *Server {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	server := &Server{URL: (&url.URL{Scheme: "http", Host: listener.Addr().String()}).String()}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.answer(conn, response)
		}
	}()
	return server
}

// Requests は、受け取った要求の数を返します。
func (s *Server) Requests() int {
	return int(s.requests.Load())
}

func (s *Server) answer(conn net.Conn, response string) {
	defer func() { _ = conn.Close() }()
	if conn.SetDeadline(time.Now().Add(connectionLimit)) != nil {
		return
	}

	reader := bufio.NewReader(conn)
	length := int64(0)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if name, value, _ := strings.Cut(line, ":"); strings.EqualFold(name, "Content-Length") {
			length, _ = strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		}
	}
	_, _ = io.CopyN(io.Discard, reader, length)
	s.requests.Add(1)
	_, _ = io.WriteString(conn, response)
}

// ErrorResponse は、body を持つ 403 の応答を返します。
func ErrorResponse(body string) string {
	return "HTTP/1.1 403 Forbidden\r\nX-Amzn-Requestid: request-1\r\nX-Amz-Request-Id: request-1\r\n" +
		"Connection: close\r\nContent-Length: " + strconv.Itoa(len(body)) + headerEnd + body
}

// CheckErrorText は、call が返すエラーの文と詳細に Mark が無く、調べるための項目が残ることを確かめます。
// call には、渡された接続先を呼び、adapter が外へ返すエラーを返す関数を渡します。
func CheckErrorText(t *testing.T, errorBody string, call func(t *testing.T, endpoint string) error) {
	t.Helper()

	t.Run("サービスが返した説明の文は残さず、状態とコードと request ID を残す", func(t *testing.T) {
		t.Parallel()

		text := errorText(t, call(t, NewServer(t, ErrorResponse(errorBody)).URL))

		assert.Contains(t, text, "http status 403, code AccessDenied, request id request-1")
	})

	t.Run("読めない応答の中身は残さず、失敗の段階を残す", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, errorText(t, call(t, NewServer(t, MalformedResponse).URL)), "request sending")
	})

	t.Run("途中で切れた本文と、終わりの読めない本文は残さず、状態を残す", func(t *testing.T) {
		t.Parallel()

		for _, response := range []string{TruncatedResponse, MalformedTrailer} {
			assert.Contains(t, errorText(t, call(t, NewServer(t, response).URL)), "http status 200")
		}
	})
}

// errorText は、err の文を返します。文と %+v の詳細のどちらかに Mark か接続先の URL があれば、失敗させます。
func errorText(t *testing.T, err error) string {
	t.Helper()

	require.Error(t, err)
	for _, text := range []string{err.Error(), fmt.Sprintf("%+v", err)} {
		assert.NotContains(t, text, Mark)
		assert.NotContains(t, text, "://")
	}
	return err.Error()
}

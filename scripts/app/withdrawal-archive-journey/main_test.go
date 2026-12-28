package main

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_completed(t *testing.T) {
	t.Parallel()
	const success = "時刻\tDEBUG\tworker.process\trun.go:278\tmessage processed\t" + `{"worker_name":"withdrawal-archive","message_id":"first"}`
	const skipped = "時刻\tDEBUG\twithdrawal-archive\thandler.go:45\tskipped a message of another event type\t" + `{"message_id":"first"}`
	const ackFailed = "時刻\tERROR\tworker.ack\trun.go:377\tack error\t" + `{"error":"ack failed"}`

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("対象の worker と配送の完了を認める", func(t *testing.T) {
			t.Parallel()
			ok, err := completed(success, "first")
			require.NoError(t, err)
			assert.True(t, ok)
		})
		t.Run("別配送の読み飛ばしで対象の完了を取り消さない", func(t *testing.T) {
			t.Parallel()
			other := strings.Replace(skipped, `"first"`, `"second"`, 1)
			ok, err := completed(success+"\n"+other, "first")
			require.NoError(t, err)
			assert.True(t, ok)
		})
		t.Run("初回のログを再投入の完了と扱わない", func(t *testing.T) {
			t.Parallel()
			ok, err := completed(success, "second")
			require.NoError(t, err)
			assert.False(t, ok)
		})
		t.Run("名前が異なる worker の成功は未完了", func(t *testing.T) {
			t.Parallel()
			other := strings.Replace(success, "withdrawal-archive", "other-worker", 1)
			ok, err := completed(other, "first")
			require.NoError(t, err)
			assert.False(t, ok)
		})
		t.Run("完了を記録する logger が異なれば未完了", func(t *testing.T) {
			t.Parallel()
			other := strings.Replace(success, "worker.process", "worker.other", 1)
			ok, err := completed(other, "first")
			require.NoError(t, err)
			assert.False(t, ok)
		})
		t.Run("ログが空なら未完了", func(t *testing.T) {
			t.Parallel()
			ok, err := completed("", "first")
			require.NoError(t, err)
			assert.False(t, ok)
		})
		t.Run("フィールドが JSON として読めない行は完了の根拠にしない", func(t *testing.T) {
			t.Parallel()
			ok, err := completed(strings.Replace(success, `{"worker_name"`, `{worker_name`, 1), "first")
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("成功ログがあっても対象配送の読み飛ばしを拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := completed(success+"\n"+skipped, "first")
			require.ErrorIs(t, err, errEventSkipped)
		})
		t.Run("成功ログがあっても Ack 失敗を拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := completed(success+"\n"+ackFailed, "first")
			require.ErrorIs(t, err, errWorkerAck)
		})
	})
}

func Test_archiveMatches(t *testing.T) {
	t.Parallel()
	body := []byte(`{"userId":"abc"}`)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("唯一の期待キーに本文が一致", func(t *testing.T) {
			t.Parallel()
			assert.True(t, archiveMatches([]string{objectKey}, body, body))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("別キーが増えたら不一致", func(t *testing.T) {
			t.Parallel()
			assert.False(t, archiveMatches([]string{objectKey, "duplicate"}, body, body))
		})
		t.Run("キーが1件でも期待キーと異なれば不一致", func(t *testing.T) {
			t.Parallel()
			assert.False(t, archiveMatches([]string{"withdrawals/other.json"}, body, body))
		})
		t.Run("両方とも空の本文は不一致", func(t *testing.T) {
			t.Parallel()
			assert.False(t, archiveMatches([]string{objectKey}, nil, nil))
		})
		t.Run("本文の改行追加も不一致", func(t *testing.T) {
			t.Parallel()
			assert.False(t, archiveMatches([]string{objectKey}, append(append([]byte(nil), body...), '\n'), body))
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("起動した子プロセスを終わらせてから戻る", func(t *testing.T) {
			t.Parallel()
			binary := stubCommand(t, "app", "exec sleep 60")
			var started *process
			err := run(func(j *journey, ctx context.Context) error {
				j.binary = binary
				if err := j.start(ctx, "api", "6060", "serve"); err != nil {
					return err
				}
				started = j.processes[0]
				return nil
			})
			require.NoError(t, err)
			select {
			case <-started.done:
			default:
				t.Fatal("子プロセスが残っています")
			}
			require.ErrorContains(t, started.err, "signal: killed")
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検証失敗を伝えて作業ディレクトリを削除する", func(t *testing.T) {
			t.Parallel()
			var path string
			err := run(func(j *journey, _ context.Context) error {
				path = j.dir
				require.DirExists(t, path)
				return errDirtyBucket
			})
			require.ErrorIs(t, err, errDirtyBucket)
			require.NoDirExists(t, path)
		})
	})
}

func Test_journey_start(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("子プロセスにポートと引数を渡してログを保存する", func(t *testing.T) {
			t.Parallel()
			binary := stubCommand(t, "app", "printf '%s %s' \"$METRICS_PORT\" \"$1\"")
			j := &journey{dir: t.TempDir(), binary: binary}
			require.NoError(t, j.start(t.Context(), "api", "6060", "serve"))
			require.Len(t, j.processes, 1)
			select {
			case <-j.processes[0].done:
			case <-t.Context().Done():
				t.Fatal("子プロセスの終了を確認できません")
			}
			require.NoError(t, j.processes[0].err)
			data, err := os.ReadFile(filepath.Join(j.dir, "api.log"))
			require.NoError(t, err)
			assert.Equal(t, "6060 serve", string(data))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("起動できなかったプロセスを待つ対象に加えない", func(t *testing.T) {
			t.Parallel()
			j := &journey{dir: t.TempDir(), binary: filepath.Join(t.TempDir(), "absent")}
			err := j.start(t.Context(), "api", "6060", "serve")
			require.ErrorIs(t, err, fs.ErrNotExist)
			require.ErrorContains(t, err, "api の起動")
			assert.Empty(t, j.processes)
		})
		t.Run("作業ディレクトリが無ければ起動しない", func(t *testing.T) {
			t.Parallel()
			j := &journey{dir: filepath.Join(t.TempDir(), "absent"), binary: "unused"}
			require.ErrorIs(t, j.start(t.Context(), "api", "6060"), fs.ErrNotExist)
			assert.Empty(t, j.processes)
		})
		t.Run("ログを作れなければ起動しない", func(t *testing.T) {
			t.Parallel()
			j := &journey{dir: t.TempDir(), binary: "unused"}
			require.ErrorIs(t, j.start(t.Context(), "absent/api", "6060"), fs.ErrNotExist)
			assert.Empty(t, j.processes)
		})
	})
}

func Test_journey_until(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("条件が満たされるまで検査を繰り返す", func(t *testing.T) {
			t.Parallel()
			calls := 0
			err := (&journey{}).until(t.Context(), "readiness", func(context.Context) (bool, error) {
				calls++
				return calls == 2, nil
			})
			require.NoError(t, err)
			assert.Equal(t, 2, calls)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検査の誤りを段階名と合わせて返し、繰り返さない", func(t *testing.T) {
			t.Parallel()
			calls := 0
			err := (&journey{}).until(t.Context(), "readiness", func(context.Context) (bool, error) {
				calls++
				return false, errWorkerAck
			})
			require.ErrorIs(t, err, errWorkerAck)
			require.ErrorContains(t, err, "readiness")
			assert.Equal(t, 1, calls)
		})
		t.Run("満たされないまま打ち切られたら失敗する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			err := (&journey{}).until(ctx, "readiness", func(context.Context) (bool, error) {
				cancel()
				return false, nil
			})
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "readiness")
		})
		t.Run("プロセス終了後は検査を続けない", func(t *testing.T) {
			t.Parallel()
			done := make(chan struct{})
			close(done)
			j := &journey{processes: []*process{{name: "api", done: done}}}
			err := j.until(t.Context(), "readiness", func(context.Context) (bool, error) {
				t.Fatal("終了したプロセスを検査しました")
				return false, nil
			})
			require.ErrorIs(t, err, errProcessExited)
		})
	})
}

func Test_query(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("対象コンテナの psql を呼び標準出力の末尾改行を除く", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", "test \"$1:$2:$3\" = exec:db:psql; printf '1\\n'"))
			t.Setenv("POSTGRES_CONTAINER", "db")
			value, err := query(t.Context(), "SELECT 1")
			require.NoError(t, err)
			assert.Equal(t, "1", value)
		})
	})
}

func Test_journey_request(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("対象パスへ指定メソッドと資格情報を渡す", func(t *testing.T) {
			t.Parallel()
			baseURL := apiStub(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.Path != "/users/test" || r.Header.Get("Authorization") != "Bearer fixture" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			j := &journey{baseURL: baseURL}
			status, err := j.request(t.Context(), http.MethodDelete, "/users/test", "fixture")
			require.NoError(t, err)
			assert.Equal(t, http.StatusNoContent, status)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("応答を得られなければ失敗する", func(t *testing.T) {
			t.Parallel()
			reached := make(chan struct{}, 1)
			baseURL := apiStub(t, func(http.ResponseWriter, *http.Request) {
				reached <- struct{}{}
				panic(http.ErrAbortHandler)
			})
			status, err := (&journey{baseURL: baseURL}).request(t.Context(), http.MethodGet, "/ready", "")
			var failure *url.Error
			require.ErrorAs(t, err, &failure)
			assert.Len(t, reached, 1)
			assert.Zero(t, status)
		})
		t.Run("要求を組み立てられなければ失敗する", func(t *testing.T) {
			t.Parallel()
			status, err := (&journey{baseURL: "http://127.0.0.1"}).request(t.Context(), "不正 な メソッド", "/ready", "")
			require.ErrorContains(t, err, "invalid method")
			assert.Zero(t, status)
		})
	})
}

func Test_journey_withdraw(t *testing.T) {
	const activeThenPending = `
case "$*" in
  *json_build_object*) printf '%s' '{"id":"event","body":"payload"}' ;;
  *) printf 't|t\n' ;;
esac`
	t.Run("正常系", func(t *testing.T) {
		t.Run("未認証を拒否し認証済みで退会した outbox の行を返す", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", activeThenPending))
			j := &journey{baseURL: withdrawalAPI(t, http.StatusUnauthorized, http.StatusNoContent)}
			id, body, err := j.withdraw(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "event", id)
			assert.Equal(t, "payload", body)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("API が準備できなければ最後の応答を添えて失敗する", func(t *testing.T) {
			t.Parallel()
			api := &process{name: "api", done: make(chan struct{})}
			baseURL := apiStub(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				close(api.done)
			})
			_, _, err := (&journey{baseURL: baseURL, processes: []*process{api}}).withdraw(t.Context())
			require.ErrorIs(t, err, errProcessExited)
			require.ErrorContains(t, err, "HTTP 503")
		})
		t.Run("初めから退会済みなら退会を要求しない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", "printf 'f|t\\n'"))
			j := &journey{baseURL: withdrawalAPI(t, http.StatusTeapot, http.StatusTeapot)}
			_, _, err := j.withdraw(t.Context())
			require.ErrorIs(t, err, errInvalidInitialState)
		})
		t.Run("退会前の状態を読めなければ失敗する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", "exit 1"))
			j := &journey{baseURL: withdrawalAPI(t, http.StatusUnauthorized, http.StatusNoContent)}
			_, _, err := j.withdraw(t.Context())
			require.ErrorContains(t, err, "退会前の状態を取得")
		})
		t.Run("未認証の退会が通ったら失敗する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", activeThenPending))
			j := &journey{baseURL: withdrawalAPI(t, http.StatusNoContent, http.StatusNoContent)}
			_, _, err := j.withdraw(t.Context())
			require.ErrorIs(t, err, errUnexpectedHTTPStatus)
			require.ErrorContains(t, err, "未認証の退会 HTTP 204")
		})
		t.Run("認証済みの退会が拒否されたら失敗する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", activeThenPending))
			j := &journey{baseURL: withdrawalAPI(t, http.StatusUnauthorized, http.StatusForbidden)}
			_, _, err := j.withdraw(t.Context())
			require.ErrorIs(t, err, errUnexpectedHTTPStatus)
			require.ErrorContains(t, err, "認証済みの退会 HTTP 403")
		})
		t.Run("退会と一致する pending の行が無ければ失敗する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "docker", `case "$*" in *json_build_object*) ;; *) printf 't|t\n' ;; esac`))
			j := &journey{baseURL: withdrawalAPI(t, http.StatusUnauthorized, http.StatusNoContent)}
			_, _, err := j.withdraw(t.Context())
			require.ErrorContains(t, err, "pending 行が1件必要です")
		})
		t.Run("401 でも退会状態が変われば認証済み要求へ進まない", func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "withdrawal-state")
			t.Setenv("JOURNEY_TEST_STATE", state)
			t.Setenv("PATH", commandStubPath(t, "docker", "if [ -f \"$JOURNEY_TEST_STATE\" ]; then printf 'f|f\\n'; else printf 't|t\\n'; fi"))
			baseURL := apiStub(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/ready":
					w.WriteHeader(http.StatusOK)
				case r.Header.Get("Authorization") != "":
					w.WriteHeader(http.StatusTeapot)
				default:
					if err := os.WriteFile(state, nil, 0o600); err != nil {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					w.WriteHeader(http.StatusUnauthorized)
				}
			})
			j := &journey{baseURL: baseURL}
			_, _, err := j.withdraw(t.Context())
			require.ErrorIs(t, err, errDeniedWithdrawalChangedState)
		})
	})
}

func Test_awsCLI(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("指定 endpoint への呼び出しで JSON 出力を選ぶ", func(t *testing.T) {
			t.Setenv(
				"PATH",
				commandStubPath(
					t,
					"aws",
					"test \"$1:$2:$3:$4:$5:$6\" = --endpoint-url:http://127.0.0.1:9324:--output:json:sqs:list-queues; printf '{}'",
				),
			)
			data, err := awsCLI(t.Context(), "http://127.0.0.1:9324", "sqs", "list-queues")
			require.NoError(t, err)
			assert.JSONEq(t, "{}", string(data))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗した操作の名前を添える", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "exit 1"))
			_, err := awsCLI(t.Context(), "http://127.0.0.1:9324", "sqs", "list-queues")
			require.ErrorContains(t, err, "sqs list-queues")
		})
	})
}

func Test_queue(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("指定キュー URL を操作に渡す", func(t *testing.T) {
			t.Setenv("CONSUMER_QUEUE_URL", "fixture-queue")
			t.Setenv(
				"PATH",
				commandStubPath(t, "aws", "test \"$5:$6:$7:$8:$9\" = sqs:receive-message:--queue-url:fixture-queue:--fixture; printf '{}'"),
			)
			data, err := queue(t.Context(), "receive-message", "--fixture")
			require.NoError(t, err)
			assert.JSONEq(t, "{}", string(data))
		})
	})
}

func Test_journey_receive(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("元配送を取得し同じ受領ハンドルの可視性を戻す", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", `
case "$6" in
  receive-message)
    printf '%s' '{"Messages":[{"MessageId":"delivery","Body":"payload","ReceiptHandle":"receipt",' \
      '"MessageAttributes":{"event_type":{"StringValue":"user.withdrawn.v1"},"message_id":{"StringValue":"event"}}}]}'
    ;;
  change-message-visibility) test "$9:${10}:${11}:${12}" = --receipt-handle:receipt:--visibility-timeout:0 ;;
  *) exit 1 ;;
esac`))
			j := &journey{}
			msg, err := j.receive(t.Context(), "event", "payload")
			require.NoError(t, err)
			assert.Equal(t, "delivery", msg.MessageID)
		})
		t.Run("空の受信は配送として扱わず待ち続ける", func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "polls")
			t.Setenv("JOURNEY_TEST_STATE", state)
			t.Setenv("PATH", commandStubPath(t, "aws", `
test "$6" = receive-message || exit 0
printf x >> "$JOURNEY_TEST_STATE"
case "$(cat "$JOURNEY_TEST_STATE")" in
  x) ;;
  xx) printf '{"Messages":[]}' ;;
  *)
    printf '%s' '{"Messages":[{"MessageId":"delivery","Body":"payload","ReceiptHandle":"receipt",' \
      '"MessageAttributes":{"event_type":{"StringValue":"user.withdrawn.v1"},"message_id":{"StringValue":"event"}}}]}'
    ;;
esac`))
			msg, err := (&journey{}).receive(t.Context(), "event", "payload")
			require.NoError(t, err)
			assert.Equal(t, "delivery", msg.MessageID)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("outbox と内容の違う配送は可視性を戻さず拒否する", func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			t.Setenv("JOURNEY_TEST_CALLS", calls)
			t.Setenv("PATH", commandStubPath(t, "aws", `
echo "$6" >> "$JOURNEY_TEST_CALLS"
printf '%s' '{"Messages":[{"MessageId":"delivery","Body":"other","ReceiptHandle":"receipt",' \
  '"MessageAttributes":{"event_type":{"StringValue":"user.withdrawn.v1"},"message_id":{"StringValue":"event"}}}]}'`))
			_, err := (&journey{}).receive(t.Context(), "event", "payload")
			require.ErrorIs(t, err, errDeliveryMismatch)
			assert.Equal(t, []string{"receive-message"}, recordedLines(t, calls))
		})
		t.Run("event_type 属性が退会イベントでない配送を拒否する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", `
printf '%s' '{"Messages":[{"MessageId":"delivery","Body":"payload","ReceiptHandle":"receipt",' \
  '"MessageAttributes":{"event_type":{"StringValue":"user.created.v1"},"message_id":{"StringValue":"event"}}}]}'`))
			_, err := (&journey{}).receive(t.Context(), "event", "payload")
			require.ErrorIs(t, err, errDeliveryMismatch)
		})
		t.Run("message_id 属性が outbox と違う配送を拒否する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", `
printf '%s' '{"Messages":[{"MessageId":"delivery","Body":"payload","ReceiptHandle":"receipt",' \
  '"MessageAttributes":{"event_type":{"StringValue":"user.withdrawn.v1"},"message_id":{"StringValue":"other"}}}]}'`))
			_, err := (&journey{}).receive(t.Context(), "event", "payload")
			require.ErrorIs(t, err, errDeliveryMismatch)
		})
		t.Run("受信に失敗したら待ち続けない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "exit 1"))
			_, err := (&journey{}).receive(t.Context(), "event", "payload")
			require.ErrorContains(t, err, "sqs receive-message")
		})
		t.Run("応答を読めなければ待ち続けない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "printf broken"))
			_, err := (&journey{}).receive(t.Context(), "event", "payload")
			require.ErrorContains(t, err, "invalid character")
		})
	})
}

func Test_replay(t *testing.T) {
	original := delivery{MessageID: "first", Body: "payload"}
	t.Run("正常系", func(t *testing.T) {
		t.Run("再投入で付いた新しい配送 ID を返す", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", `printf '%s' '{"MessageId":"second"}'`))
			id, err := replay(t.Context(), original)
			require.NoError(t, err)
			assert.Equal(t, "second", id)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("再投入に失敗したら ID を返さない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "exit 1"))
			id, err := replay(t.Context(), original)
			require.ErrorContains(t, err, "sqs send-message")
			assert.Empty(t, id)
		})
		t.Run("応答を読めなければ ID を返さない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "printf broken"))
			id, err := replay(t.Context(), original)
			require.ErrorContains(t, err, "invalid character")
			assert.Empty(t, id)
		})
		t.Run("再投入が元と同じ配送 ID を返したら拒否する", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", `
test "$6:$9:${10}:${11}:${12}" = 'send-message:--message-body:payload:--message-attributes:{"message_id":{"DataType":"String","StringValue":"event"}}'
printf '%s' '{"MessageId":"same"}'`))
			msg := delivery{
				MessageID: "same", Body: "payload",
				MessageAttributes: map[string]messageAttribute{"message_id": {DataType: "String", StringValue: "event"}},
			}
			_, err := replay(t.Context(), msg)
			require.ErrorIs(t, err, errRepeatedDeliveryID)
		})
	})
}

func Test_journey_keys(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("指定バケットのキー集合を取得する", func(t *testing.T) {
			t.Setenv("OBJECT_STORAGE_BUCKET", "fixture-bucket")
			t.Setenv(
				"PATH",
				commandStubPath(t, "aws", `test "$5:$6:$7:$8:$9:${10}" = 's3api:list-objects-v2:--bucket:fixture-bucket:--query:Contents[].Key'
printf '%s' '["first","second"]'`),
			)
			j := &journey{}
			keys, err := j.keys(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []string{"first", "second"}, keys)
		})
		t.Run("空のバケットはキー無しとして返す", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "printf null"))
			keys, err := (&journey{}).keys(t.Context())
			require.NoError(t, err)
			assert.Empty(t, keys)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("取得の失敗を空のバケットと扱わない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "exit 1"))
			_, err := (&journey{}).keys(t.Context())
			require.ErrorContains(t, err, "s3api list-objects-v2")
		})
	})
}

func Test_journey_verifyArchive(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("worker 完了と期待キーがあっても本文の差を拒否する", func(t *testing.T) {
			dir := t.TempDir()
			const success = "時刻\tDEBUG\tworker.process\trun.go:278\tmessage processed\t" + `{"worker_name":"withdrawal-archive","message_id":"first"}`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "worker.log"), []byte(success), 0o600))
			t.Setenv("JOURNEY_TEST_KEY", objectKey)
			t.Setenv("PATH", commandStubPath(t, "aws", `
case "$6" in
  list-objects-v2) printf '["%s"]' "$JOURNEY_TEST_KEY" ;;
  get-object) test "${10}" = "$JOURNEY_TEST_KEY"; printf 'wrong payload' > "${11}" ;;
  *) exit 1 ;;
esac`))
			j := &journey{dir: dir}
			require.ErrorIs(t, j.verifyArchive(t.Context(), "first", "payload"), errArchiveMismatch)
		})
		t.Run("証跡の取得に失敗したら前回取得した本文で合格にしない", func(t *testing.T) {
			dir := t.TempDir()
			const success = "時刻\tDEBUG\tworker.process\trun.go:278\tmessage processed\t" + `{"worker_name":"withdrawal-archive","message_id":"second"}`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "worker.log"), []byte(success), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "archive.json"), []byte("payload"), 0o600))
			t.Setenv("JOURNEY_TEST_KEY", objectKey)
			t.Setenv("PATH", commandStubPath(t, "aws", `
test "$6" = list-objects-v2 || exit 1
printf '["%s"]' "$JOURNEY_TEST_KEY"`))
			require.ErrorContains(t, (&journey{dir: dir}).verifyArchive(t.Context(), "second", "payload"), "s3api get-object")
		})
		t.Run("worker のログを読めなければ完了を待ち続けない", func(t *testing.T) {
			t.Parallel()
			j := &journey{dir: t.TempDir()}
			require.ErrorIs(t, j.verifyArchive(t.Context(), "first", "payload"), fs.ErrNotExist)
		})
	})
}

func Test_journey_check(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("初回と再投入の両方で同じ証跡を確かめる", func(t *testing.T) {
			t.Setenv("JOURNEY_TEST_BODY", "payload")
			j, calls := stubJourney(t)
			require.NoError(t, j.check(journeyContext(t, j)))
			assert.Equal(t, []string{"api", "relay", "worker"}, processNames(j))
			assert.Equal(t, []string{
				"list-objects-v2",
				"receive-message", "change-message-visibility", "list-objects-v2", "get-object",
				"send-message", "list-objects-v2", "get-object",
			}, recordedLines(t, calls))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("退会を確かめられなければ relay を起動しない", func(t *testing.T) {
			t.Setenv("JOURNEY_TEST_BODY", "payload")
			j, _ := stubJourney(t)
			j.baseURL = withdrawalAPI(t, http.StatusNoContent, http.StatusNoContent)
			require.ErrorIs(t, j.check(journeyContext(t, j)), errUnexpectedHTTPStatus)
			assert.Equal(t, []string{"api"}, processNames(j))
		})
		t.Run("初回配送が outbox と違えば worker を起動しない", func(t *testing.T) {
			t.Setenv("JOURNEY_TEST_BODY", "other")
			j, _ := stubJourney(t)
			require.ErrorIs(t, j.check(journeyContext(t, j)), errDeliveryMismatch)
			assert.Equal(t, []string{"api", "relay"}, processNames(j))
		})
		t.Run("再投入した配送を worker が読み飛ばしたら初回の完了で合格にしない", func(t *testing.T) {
			t.Setenv("JOURNEY_TEST_BODY", "payload")
			j, _ := stubJourney(t)
			j.binary = stubCommand(t, "app", `
if [ "$1" = worker ]; then
  printf 'time\tDEBUG\tworker.process\trun.go\tmessage processed\t{"worker_name":"withdrawal-archive","message_id":"delivery"}\n'
  printf 'time\tDEBUG\twithdrawal-archive\thandler.go\tskipped a message of another event type\t{"message_id":"replayed"}\n'
fi
exec sleep 60`)
			require.ErrorIs(t, j.check(journeyContext(t, j)), errEventSkipped)
		})
		t.Run("保存先が空でなければ退会や配送を開始しない", func(t *testing.T) {
			t.Setenv("PATH", commandStubPath(t, "aws", "printf '%s' '[\"unexpected.json\"]'"))
			j := &journey{}
			require.ErrorIs(t, j.check(t.Context()), errDirtyBucket)
			assert.Empty(t, j.processes)
		})
	})
}

func commandStubPath(t *testing.T, name, body string) string {
	t.Helper()
	stub := stubCommand(t, name, body)
	return filepath.Dir(stub) + string(os.PathListSeparator) + os.Getenv("PATH")
}

func stubCommand(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	// 書き込み用に開いている間に別のテストが fork すると、子が記述子を持ち続け、実行が ETXTBSY で失敗する。
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o700)) //nolint:gosec // 一時ディレクトリ内でテスト用コマンドを実行する。
	return path
}

// apiStub は、要求を handler に渡すサーバを立て、その URL を返します。
// keep-alive は無効にします。request が使う既定の接続はプロセスで共有され、並列のテストがサーバを閉じると
// 待機中の接続も一緒に閉じられるためです。
func apiStub(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.Config.SetKeepAlivesEnabled(false)
	server.Start()
	t.Cleanup(server.Close)
	return server.URL
}

func withdrawalAPI(t *testing.T, anonymous, authenticated int) string {
	t.Helper()
	return apiStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ready":
			w.WriteHeader(http.StatusOK)
		case r.Method != http.MethodDelete || r.URL.Path != "/v1/users/"+userID:
			w.WriteHeader(http.StatusNotFound)
		case r.Header.Get("Authorization") == "":
			w.WriteHeader(anonymous)
		case r.Header.Get("Authorization") == "Bearer debug:"+userID:
			w.WriteHeader(authenticated)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
}

// stubJourney は、配送の本文を環境変数 JOURNEY_TEST_BODY から受け取ります。
func stubJourney(t *testing.T) (*journey, string) {
	t.Helper()
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("JOURNEY_TEST_CALLS", calls)
	t.Setenv("PATH", commandStubPath(t, "docker", `
case "$*" in
  *json_build_object*) printf '%s' '{"id":"event","body":"payload"}' ;;
  *published_at*) printf 'event\n' ;;
  *) printf 't|t\n' ;;
esac`))
	t.Setenv("PATH", commandStubPath(t, "aws", `
seen=0
if [ -f "$JOURNEY_TEST_CALLS" ]; then seen=1; fi
echo "$6" >> "$JOURNEY_TEST_CALLS"
case "$6" in
  list-objects-v2) if [ "$seen" = 0 ]; then printf null; else printf '["withdrawals/%s.json"]' "`+userID+`"; fi ;;
  receive-message)
    printf '{"Messages":[{"MessageId":"delivery","Body":"%s","ReceiptHandle":"receipt",' "$JOURNEY_TEST_BODY"
    printf '%s' '"MessageAttributes":{"event_type":{"StringValue":"user.withdrawn.v1"},"message_id":{"StringValue":"event"}}}]}'
    ;;
  send-message) printf '%s' '{"MessageId":"replayed"}' ;;
  get-object) printf payload > "${11}" ;;
esac`))
	binary := stubCommand(t, "app", `
if [ "$1" = worker ]; then
  for id in delivery replayed; do
    printf 'time\tDEBUG\tworker.process\trun.go\tmessage processed\t{"worker_name":"withdrawal-archive","message_id":"%s"}\n' "$id"
  done
fi
exec sleep 60`)
	return &journey{
		dir: t.TempDir(), binary: binary,
		baseURL: withdrawalAPI(t, http.StatusUnauthorized, http.StatusNoContent),
	}, calls
}

func journeyContext(t *testing.T, j *journey) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		for _, p := range j.processes {
			<-p.done
		}
	})
	return ctx
}

func processNames(j *journey) []string {
	names := make([]string, 0, len(j.processes))
	for _, p := range j.processes {
		names = append(names, p.name)
	}
	return names
}

func recordedLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // テスト内で組み立てた一時パス
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

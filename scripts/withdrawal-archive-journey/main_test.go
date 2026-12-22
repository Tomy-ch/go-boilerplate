package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検証失敗を伝えて作業ディレクトリを削除する", func(t *testing.T) {
			t.Parallel()
			var path string
			err := run(func(_ context.Context, j *journey) error {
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
}

func Test_journey_until(t *testing.T) {
	t.Parallel()
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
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
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.Path != "/users/test" || r.Header.Get("Authorization") != "Bearer fixture" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(server.Close)
			j := &journey{baseURL: server.URL}
			status, err := j.request(t.Context(), http.MethodDelete, "/users/test", "fixture")
			require.NoError(t, err)
			assert.Equal(t, http.StatusNoContent, status)
		})
	})
}

func Test_journey_withdraw(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("401 でも退会状態が変われば認証済み要求へ進まない", func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "withdrawal-state")
			t.Setenv("JOURNEY_TEST_STATE", state)
			t.Setenv("PATH", commandStubPath(t, "docker", "if [ -f \"$JOURNEY_TEST_STATE\" ]; then printf 'f|f\\n'; else printf 't|t\\n'; fi"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			}))
			t.Cleanup(server.Close)
			j := &journey{baseURL: server.URL}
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
	})
}

func Test_replay(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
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
	})
}

func Test_journey_check(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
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
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o700)) //nolint:gosec // 一時ディレクトリ内でテスト用コマンドを実行する。
	return path
}
